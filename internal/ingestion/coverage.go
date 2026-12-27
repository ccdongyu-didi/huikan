package ingestion

import (
	"time"

	"huikan/internal/calendar"
)

func CoverageGaps(periods []calendar.Range, from, to string) []calendar.Range {
	if from == "" || from > to {
		return nil
	}
	shift := func(value string, days int) string {
		date, _ := time.Parse(time.DateOnly, value)
		return date.AddDate(0, 0, days).Format(time.DateOnly)
	}
	var gaps []calendar.Range
	for _, period := range periods {
		if period.To < from || period.From > to {
			continue
		}
		if period.From > from {
			gaps = append(gaps, calendar.Range{From: from, To: shift(period.From, -1)})
		}
		from = shift(period.To, 1)
	}
	if from <= to {
		gaps = append(gaps, calendar.Range{From: from, To: to})
	}
	return gaps
}
