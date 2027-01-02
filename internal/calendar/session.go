package calendar

import (
	"time"
	_ "time/tzdata"
)

type Range struct {
	From string `json:"from"`
	To   string `json:"to"`
}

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

func Sessions(from, to string) []string {
	first, firstErr := time.Parse(time.DateOnly, from)
	last, lastErr := time.Parse(time.DateOnly, to)
	result := make([]string, 0)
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
		result = append(result, key)
	}
	return result
}

func NewYork() *time.Location { return newYork }

var newYork = func() *time.Location {
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		panic(err)
	}
	return location
}()

func IsSession(date string) bool {
	return len(Sessions(date, date)) == 1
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

// RegularHours returns the scheduled New York trading window for the local
// date containing t. The close includes the closing print on shortened days.
func RegularHours(t time.Time) (open, close time.Time, ok bool) {
	y, m, d := t.In(newYork).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if !IsSession(day.Format(time.DateOnly)) {
		return time.Time{}, time.Time{}, false
	}
	return time.Date(y, m, d, 9, 30, 0, 0, newYork), sessionClose(day), true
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
func PreviousSession(date time.Time) time.Time {
	for day := date.AddDate(0, 0, -1); ; day = day.AddDate(0, 0, -1) {
		if IsSession(day.Format(time.DateOnly)) {
			return day
		}
	}
}

// NextClose uses the same New York session boundaries as CompletedSession.
func NextClose(now time.Time) time.Time {
	for d := now.In(newYork); ; d = d.AddDate(0, 0, 1) {
		if _, close, ok := RegularHours(d); ok && now.Before(close) {
			return close
		}
	}
}
