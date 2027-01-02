package market

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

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
