package market

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"huikan/internal/calendar"
)

type VIXClose struct {
	AsOf  string
	Value float64
}

func RecentSPY(now time.Time) Range {
	return Range{"SPY", now.AddDate(0, -13, 0).Format(time.DateOnly), calendar.CompletedSession(now)}
}

func loadVIX(ctx context.Context, client *http.Client) ([]VIXClose, error) {
	const url = "https://cdn-api.cboe.com/api/global/us_indices/daily_prices/VIX_History.csv"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "text/csv, text/plain, */*")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, httpFailure(response)
	}
	return readVIX(io.LimitReader(response.Body, 2<<20))
}

func readVIX(source io.Reader) ([]VIXClose, error) {
	reader := csv.NewReader(source)
	header, err := reader.Read()
	if err != nil || len(header) < 5 || header[0] != "DATE" || header[4] != "CLOSE" {
		return nil, errors.New("invalid Cboe CSV header")
	}
	byDate := make(map[string]float64)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		date, dateErr := time.Parse("01/02/2006", record[0])
		value, valueErr := strconv.ParseFloat(record[4], 64)
		if dateErr != nil || valueErr != nil || value <= 0 || !finite(value) {
			continue
		}
		key := date.Format(time.DateOnly)
		if prev, ok := byDate[key]; ok && prev != value {
			value = 0
		}
		byDate[key] = value
	}
	if len(byDate) == 0 {
		return nil, errors.New("no VIX closing prices")
	}
	history := make([]VIXClose, 0, len(byDate))
	for date, value := range byDate {
		if value > 0 {
			history = append(history, VIXClose{AsOf: date, Value: value})
		}
	}
	slices.SortFunc(history, func(a, b VIXClose) int { return strings.Compare(a.AsOf, b.AsOf) })
	return history, nil
}

const HistoryStart = "2000-01-03"

// Research asks only for missing public observations. A stored SPY close
// never counts as evidence for VIX, or vice versa. The Cboe VIX feed is a
// single file, even when only one date needs updating.
func (c *Client) Research(parent context.Context, now time.Time, confirmed map[string]Day, reference bool) (Series, Series) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	end := calendar.CompletedSession(now)
	if reference {
		end = min(end, "2025-12-31")
	}
	var vixDates []string
	var runs [][]string
	contiguous := false
	for _, d := range calendar.Sessions(HistoryStart, end) {
		day := confirmed[d]
		if day.VIX == nil {
			vixDates = append(vixDates, d)
		}
		if day.Close == nil {
			if !contiguous {
				runs = append(runs, nil)
			}
			i := len(runs) - 1
			runs[i] = append(runs[i], d)
		}
		contiguous = day.Close == nil
	}
	ch := make(chan Series, 1)
	go func() {
		ch <- c.resolve(ctx, volatility, Range{"VIX", HistoryStart, end}, vixDates, now).Series
	}()
	// Bound traffic on a badly fragmented database. Coalesce ranges, but
	// never replace a confirmed row that happens to lie inside the request.
	const maxRequests = 8
	for len(runs) > maxRequests {
		var merged [][]string
		for i := 0; i < len(runs); i += 2 {
			dates := runs[i]
			if i+1 < len(runs) {
				dates = append(dates, runs[i+1]...)
			}
			merged = append(merged, dates)
		}
		runs = merged
	}
	// Fetch newer gaps first, then report both prices and gaps in date order.
	parts := make([]Series, len(runs))
	for i := len(runs) - 1; i >= 0; i-- {
		dates := runs[i]
		key := Range{"SPY", dates[0], dates[len(dates)-1]}
		parts[i] = c.resolve(ctx, study, key, dates, now).Series
	}
	if len(parts) == 1 {
		return parts[0], <-ch
	}
	var prices Series
	origins, missing := make(map[string]Origin), make(map[string]Gap)
	var retry time.Time
	for _, part := range parts {
		prices.Candles = append(prices.Candles, part.Candles...)
		maps.Copy(origins, part.Coverage.ByDate)
		for _, gap := range part.Coverage.Gaps {
			missing[gap.Date] = gap
		}
		if at, err := time.Parse(time.RFC3339, part.Coverage.RetryAt); err == nil && (retry.IsZero() || at.Before(retry)) {
			retry = at
		}
		if len(part.Candles) > 0 {
			if prices.Source == "" {
				prices.Source = part.Source
			} else if prices.Source != part.Source {
				prices.Source = "多来源"
			}
		}
		if prices.Failure == "" || part.Failure == "rate_limited" {
			prices.Failure = part.Failure
		}
		prices.Stale = prices.Stale || part.Stale
	}
	prices.Coverage = Summarize(slices.Concat(runs...), origins, missing)
	if !retry.IsZero() {
		prices.Coverage.RetryAt = retry.Format(time.RFC3339)
	}
	return prices, <-ch
}
