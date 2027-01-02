package market

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestResearchDisjointGaps(t *testing.T) {
	now := time.Date(2000, 1, 7, 22, 0, 0, 0, time.UTC)
	close, vol := 100., 18.
	saved := map[string]Day{
		"2000-01-03": {VIX: &vol},
		"2000-01-04": {VIX: &vol, Close: &close},
		"2000-01-05": {VIX: &vol},
		"2000-01-06": {VIX: &vol, Close: &close},
		"2000-01-07": {VIX: &vol},
	}
	var requested []int
	c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "query1.finance.yahoo.com" {
			return reply(503, ""), nil
		}
		start, _ := strconv.ParseInt(r.URL.Query().Get("period1"), 10, 64)
		day := time.Unix(start, 0).UTC().Day()
		requested = append(requested, day)
		if day == 3 {
			return reply(429, ""), nil
		}
		return reply(200, fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},"timestamp":[%d],"indicators":{"quote":[{"close":[101]}]}}]}}`, start+15*3600)), nil
	})
	spy, vix := c.Research(context.Background(), now, saved, false)
	if !slices.Equal(requested, []int{7, 5, 3}) || vix.Coverage.Status != "no_sessions" {
		t.Fatal(requested, vix)
	}
	if len(spy.Candles) != 2 || spy.Candles[0].Date != "2000-01-05" || spy.Candles[1].Date != "2000-01-07" ||
		spy.Source != yahoo || spy.Coverage.Status != "partial" || spy.Coverage.Through != "2000-01-07" ||
		len(spy.Coverage.Gaps) != 1 || spy.Coverage.Gaps[0].Date != "2000-01-03" ||
		spy.Coverage.RetryAt == "" || spy.Failure != "rate_limited" {
		t.Fatal(spy)
	}
}

type vixFeed struct{ calls int }

func (f *vixFeed) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Host == "api.nasdaq.com" {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"data":{"symbol":"SPY","tradesTable":{"rows":[{"date":"12/11/2026","open":"600","low":"599","high":"601","close":"600"}]}}}`))}, nil
	}
	if r.URL.Host != "cdn-api.cboe.com" {
		return nil, http.ErrNotSupported
	}
	f.calls++
	if r.URL.Host != "cdn-api.cboe.com" || r.URL.Path != "/api/global/us_indices/daily_prices/VIX_History.csv" {
		return nil, http.ErrNotSupported
	}
	status := 200
	if f.calls > 1 {
		status = 503
	}
	csv := "DATE,OPEN,HIGH,LOW,CLOSE\n12/11/2026,29,34,29,30\n12/09/2026,23,23,21,22\n12/10/2026,32,34,30,32\n"
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(csv))}, nil
}

func TestSnapshotKeepsSPYAndVIXHistory(t *testing.T) {
	feed := &vixFeed{}
	c := NewClient(&http.Client{Transport: feed})
	t.Setenv("NO_PROXY", "*")
	now := time.Date(2026, 12, 11, 22, 0, 0, 0, time.UTC)
	c.Clock = func() time.Time { return now }
	want := []VIXClose{{"2026-12-09", 22}, {"2026-12-10", 32}, {"2026-12-11", 30}}
	for _, tc := range []struct {
		name  string
		stale bool
		calls int
	}{{"fresh", false, 1}, {"cached", false, 1}, {"refresh failed", true, 2}} {
		if tc.stale {
			now = now.Add(11 * time.Minute)
		}
		spy, vol := c.Research(context.Background(), now, nil, false)
		var history []VIXClose
		for _, row := range vol.Candles {
			history = append(history, VIXClose{row.Date, row.Close})
		}
		stale, candles, priceStale := vol.Stale, spy.Candles, spy.Stale
		if stale != tc.stale || !slices.Equal(history, want) || feed.calls != tc.calls {
			t.Fatalf("%s: history=%v stale=%v calls=%d", tc.name, history, stale, feed.calls)
		}
		if priceStale || len(candles) != 1 || candles[0].Close != 600 {
			t.Fatalf("%s: candles=%v stale=%v", tc.name, candles, priceStale)
		}
	}
}
