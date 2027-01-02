package market

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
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

// Research runs independent public requests. Local values only remove dates
// from the caller's needs and never enter the shared transport or cache.
func (c *Client) Research(parent context.Context, now time.Time, local map[string]Day, reference bool) (Series, Series) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	spy := RecentSPY(now)
	vx := Range{"VIX", "2000-01-03", spy.To}
	if reference {
		vx.To = min(vx.To, "2025-12-31")
	}
	missing := func(key Range) []string {
		var dates []string
		for _, d := range calendar.Sessions(key.From, key.To) {
			day := local[d]
			if (key.Symbol == "SPY" && day.Close == nil) || (key.Symbol == "VIX" && day.VIX == nil) {
				dates = append(dates, d)
			}
		}
		return dates
	}
	ch := make(chan Series, 1)
	go func() { ch <- c.resolve(ctx, volatility, vx, missing(vx), now).Series }()
	var prices Series
	if !reference {
		prices = c.resolve(ctx, study, spy, missing(spy), now).Series
	}
	return prices, <-ch
}
