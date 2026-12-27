package leaps

import (
	"math"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/market"
)

type Day = market.Day

func number(value float64) *float64 { return &value }

func validDate(value string) bool {
	day, err := time.Parse(time.DateOnly, value)
	return err == nil && day.Year() >= 2000 && day.Year() <= 2100
}

// Same-boundary tolerance is for floating-point arithmetic, not display rounding.
func equal(a, b float64) bool {
	return math.Abs(a-b) <= 8*(math.Nextafter(1, 2)-1)*math.Max(1, math.Max(math.Abs(a), math.Abs(b)))
}

func atLeast(a, b float64) bool { return a > b || equal(a, b) }

func atMost(a, b float64) bool { return a < b || equal(a, b) }

func strictlyAbove(a, b float64) bool { return a > b && !equal(a, b) }

// Align includes empty rows for missing NYSE sessions so they cannot shorten a window.
func Align(rows map[string]Day, from, to string) []Day {
	dates := calendar.Sessions(from, to)
	result := make([]Day, len(dates))
	for i, key := range dates {
		result[i] = rows[key]
		result[i].Date = key
	}
	return result
}

func ValidRange(from, to string) bool {
	return validDate(from) && validDate(to) && from <= to
}
