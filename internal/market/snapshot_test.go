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
	now := time.Now().UTC()
	key := RecentSPY(now)
	c.Primary.Store(key, []Candle{{Date: key.To, Close: 600}}, now)
	want := []VIXClose{{"2026-12-09", 22}, {"2026-12-10", 32}, {"2026-12-11", 30}}
	for _, tc := range []struct {
		name  string
		stale bool
		calls int
	}{{"fresh", false, 1}, {"cached", false, 1}, {"refresh failed", true, 2}} {
		if tc.stale {
			c.snapshot.checked = time.Time{}
		}
		history, stale, candles, priceStale := c.Snapshot(context.Background())
		if stale != tc.stale || !slices.Equal(history, want) || feed.calls != tc.calls {
			t.Fatalf("%s: history=%v stale=%v calls=%d", tc.name, history, stale, feed.calls)
		}
		if priceStale || len(candles) != 1 || candles[0].Close != 600 {
			t.Fatalf("%s: candles=%v stale=%v", tc.name, candles, priceStale)
		}
	}
}
