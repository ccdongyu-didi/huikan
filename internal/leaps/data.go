package leaps

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

type Day struct {
	Date  string   `json:"date"`
	Close *float64 `json:"close,omitempty"`
	VIX   *float64 `json:"vix,omitempty"`
}

func number(value float64) *float64 { return &value }

func validDate(value string) bool {
	day, err := time.Parse(time.DateOnly, value)
	return err == nil && day.Year() >= 2000 && day.Year() <= 2100
}

// Same-boundary tolerance is for floating-point arithmetic, not display rounding.
func equal(a, b float64) bool {
	return math.Abs(a-b) <= 8*(math.Nextafter(1, 2)-1)*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}

func atLeast(a, b float64) bool       { return a > b || equal(a, b) }
func atMost(a, b float64) bool        { return a < b || equal(a, b) }
func strictlyAbove(a, b float64) bool { return a > b && !equal(a, b) }

func observed(date time.Time) time.Time {
	switch date.Weekday() {
	case time.Saturday:
		return date.AddDate(0, 0, -1)
	case time.Sunday:
		return date.AddDate(0, 0, 1)
	default:
		return date
	}
}

func nthWeekday(year int, month time.Month, weekday time.Weekday, occurrence int) time.Time {
	first := time.Date(year, month, 1, 0, 0, 0, 0, time.UTC)
	return first.AddDate(0, 0, (int(weekday-first.Weekday())+7)%7+7*(occurrence-1))
}

func goodFriday(year int) time.Time {
	// Gregorian computus, then move from Easter Sunday to Friday.
	a, b, c := year%19, year/100, year%100
	d, e, f := b/4, b%4, (b+8)/25
	g := (b - f + 1) / 3
	h := (19*a + b - d - g + 15) % 30
	i, k := c/4, c%4
	l := (32 + 2*e + 2*i - h - k) % 7
	m := (a + 11*h + 22*l) / 451
	offset := h + l - 7*m + 114
	return time.Date(year, time.Month(offset/31), offset%31+1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, -2)
}

func closures(year int) map[string]bool {
	fixed := func(month time.Month, day int) time.Time {
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	}
	days := map[string]bool{}
	newYear := fixed(time.January, 1)
	if newYear.Weekday() != time.Saturday {
		days[observed(newYear).Format(time.DateOnly)] = true
	}
	memorialDay := fixed(time.May, 31)
	memorialDay = memorialDay.AddDate(0, 0, -(int(memorialDay.Weekday()-time.Monday)+7)%7)
	for _, date := range []time.Time{
		nthWeekday(year, time.January, time.Monday, 3),
		nthWeekday(year, time.February, time.Monday, 3),
		goodFriday(year), memorialDay, observed(fixed(time.July, 4)),
		nthWeekday(year, time.September, time.Monday, 1),
		nthWeekday(year, time.November, time.Thursday, 4),
		observed(fixed(time.December, 25)),
	} {
		days[date.Format(time.DateOnly)] = true
	}
	if year >= 2022 {
		days[observed(fixed(time.June, 19)).Format(time.DateOnly)] = true
	}
	for _, date := range []string{
		"2001-09-11", "2001-09-12", "2001-09-13", "2001-09-14",
		"2004-06-11", "2007-01-02", "2012-10-29", "2012-10-30", "2018-12-05", "2025-01-09",
	} {
		days[date] = true
	}
	return days
}

// Align includes empty rows for missing NYSE sessions so they cannot shorten a window.
func Align(rows map[string]Day, from, to string) []Day {
	first, firstErr := time.Parse(time.DateOnly, from)
	last, lastErr := time.Parse(time.DateOnly, to)
	result := make([]Day, 0)
	if firstErr != nil || lastErr != nil {
		return result
	}
	closed := closures(first.Year())
	for date := first; !date.After(last); date = date.AddDate(0, 0, 1) {
		if date.Month() == time.January && date.Day() == 1 {
			closed = closures(date.Year())
		}
		key := date.Format(time.DateOnly)
		if date.Weekday() == time.Saturday || date.Weekday() == time.Sunday || closed[key] {
			continue
		}
		day := rows[key]
		day.Date = key
		result = append(result, day)
	}
	return result
}

func ReadCSV(source io.Reader) ([]Day, error) {
	reader := csv.NewReader(source)
	header, err := reader.Read()
	if err != nil {
		return nil, errors.New("CSV 为空或表头无效")
	}
	index := make(map[string]int)
	for i, column := range header {
		key := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(column, "\ufeff")))
		index[key] = i
	}
	dateIndex, hasDate := index["date"]
	closeIndex, hasClose := index["close"]
	vixIndex, hasVIX := index["vix"]
	if !hasDate || (!hasClose && !hasVIX) {
		return nil, errors.New("CSV 需要 date 以及 close 或 vix 列")
	}
	var days []Day
	seen := make(map[string]bool)
	for line := 2; ; line++ {
		row, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("CSV 第 %d 行列数或格式错误", line)
		}
		date := strings.TrimSpace(row[dateIndex])
		if !validDate(date) || seen[date] || len(days) >= 27000 {
			return nil, fmt.Errorf("CSV 第 %d 行日期无效、重复或超出容量", line)
		}
		seen[date] = true
		day := Day{Date: date}
		for _, field := range []struct {
			include bool
			index   int
			value   **float64
		}{{hasClose, closeIndex, &day.Close}, {hasVIX, vixIndex, &day.VIX}} {
			if field.include {
				raw := strings.TrimSpace(row[field.index])
				if raw == "" || raw == "." {
					continue
				}
				value, err := strconv.ParseFloat(raw, 64)
				if err != nil || !(value >= 0.000001 && value <= 1e9) {
					return nil, fmt.Errorf("CSV 第 %d 行价格或 VIX 无效", line)
				}
				*field.value = number(value)
			}
		}
		if day.Close != nil && !IsSession(date) {
			return nil, fmt.Errorf("CSV 第 %d 行含非交易日 SPY 收盘价", line)
		}
		if day.Close != nil || day.VIX != nil {
			days = append(days, day)
		}
	}
	if len(days) == 0 {
		return nil, errors.New("CSV 没有可导入的价格或 VIX")
	}
	return days, nil
}

var newYork = func() *time.Location {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return location
}()

func ValidRange(from, to string) bool {
	return validDate(from) && validDate(to) && from <= to
}

func IsSession(date string) bool {
	return len(Align(nil, date, date)) == 1
}

func CompletedSession(now time.Time) string {
	local := now.In(newYork)
	day := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if local.Before(sessionClose(day)) {
		day = day.AddDate(0, 0, -1)
	}
	for !IsSession(day.Format(time.DateOnly)) {
		day = day.AddDate(0, 0, -1)
	}
	return day.Format(time.DateOnly)
}

func sessionClose(day time.Time) time.Time {
	hour := 16
	// Early-close sessions keep their daily bar. Before the scheduled close use
	// the previous day even if a market source already exposes an intraday bar.
	thanksgiving := nthWeekday(day.Year(), time.November, time.Thursday, 4)
	if day.Equal(thanksgiving.AddDate(0, 0, 1)) ||
		(day.Month() == time.July && day.Day() == 3) ||
		(day.Month() == time.December && day.Day() == 24) {
		hour = 13
	}
	return time.Date(day.Year(), day.Month(), day.Day(), hour, 0, 0, 0, newYork)
}
