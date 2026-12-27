package market

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"huikan/internal/calendar"
)

type Day struct {
	Date  string   `json:"date"`
	Close *float64 `json:"close,omitempty"`
	VIX   *float64 `json:"vix,omitempty"`
}

func validDate(value string) bool {
	day, err := time.Parse(time.DateOnly, value)
	return err == nil && day.Year() >= 2000 && day.Year() <= 2100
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
				*field.value = &value
			}
		}
		if day.Close != nil && !calendar.IsSession(date) {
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

func ReadCompletedCSV(source io.Reader, now time.Time) ([]Day, error) {
	days, err := ReadCSV(source)
	if err != nil {
		return nil, err
	}
	latest := calendar.CompletedSession(now)
	for _, day := range days {
		if day.Date > latest {
			return nil, errors.New("CSV 含尚未收盘的日期 " + day.Date)
		}
	}
	return days, nil
}
