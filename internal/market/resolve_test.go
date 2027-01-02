package market

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"huikan/internal/calendar"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func fixture(t *testing.T, now *time.Time, f transport) *Client {
	t.Helper()
	t.Setenv("NO_PROXY", "*")
	c := NewClient(&http.Client{Transport: f})
	c.Clock = func() time.Time { return *now }
	return c
}
func reply(code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}
}
func primary(rows string) *http.Response {
	return reply(200, `{"data":{"symbol":"SPY","tradesTable":{"rows":[`+rows+`]}}}`)
}
func row(day string, n int) string {
	return fmt.Sprintf(`{"date":"%s","open":"%[2]d","high":"%[2]d","low":"%[2]d","close":"%[2]d"}`, day, n)
}

func TestCompletedAtAcquisition(t *testing.T) {
	for _, tc := range []struct{ at, through, date string }{
		{"2025-12-18T20:55:00Z", "2025-12-17", "2025-12-18"},
		{"2025-11-28T17:59:00Z", "2025-11-26", "2025-11-28"},
	} {
		start, _ := time.Parse(time.RFC3339, tc.at)
		date, _ := time.Parse(time.DateOnly, tc.date)
		prev, _ := time.Parse(time.DateOnly, tc.through)
		now := start
		calls := 0
		client := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				if r.URL.Query().Get("todate") != tc.through {
					t.Error("open session requested")
				}
				now = start.Add(6 * time.Minute)
				return primary(row(prev.Format("01/02/2006"), 98) + "," + row(date.Format("01/02/2006"), 99)), nil
			}
			return primary(row(prev.Format("01/02/2006"), 98) + "," + row(date.Format("01/02/2006"), 102)), nil
		})
		key := Range{"SPY", tc.through, tc.date}
		first := client.Chart(context.Background(), key, key.From, start)
		if len(first.Candles) != 1 || first.Coverage.Through != tc.through {
			t.Fatal(first)
		}
		now = start.Add(10 * time.Minute)
		second := client.Chart(context.Background(), key, key.From, now)
		if calls != 2 || len(second.Candles) != 2 || second.Candles[1].Close != 102 {
			t.Fatal(second, calls)
		}
		for _, feed := range []string{nasdaq, yahoo, cboe, vix, previous} {
			k := requestKey{Range: key, feed: feed, cutoff: tc.date}
			if got := validate(k, []Candle{{Date: tc.date, Open: 99, High: 99, Low: 99, Close: 99}}, start); len(got) != 0 {
				t.Fatal(feed, got)
			}
		}
	}
	if dates := calendar.Sessions("2025-12-31", "2026-01-05"); !slices.Equal(dates, []string{"2025-12-31", "2026-01-02", "2026-01-05"}) {
		t.Fatal(dates)
	}
}
func TestValidatePublicRows(t *testing.T) {
	now := time.Date(2026, 1, 6, 0, 0, 0, 0, time.UTC)
	k := requestKey{Range: Range{"SPY", "2025-12-31", "2026-01-05"}, feed: nasdaq, cutoff: "2026-01-05"}
	good := Candle{Date: "2026-01-02", Open: 1, Low: 1, High: 2, Close: 2}
	for _, tc := range []struct {
		feed  string
		extra Candle
		count int
	}{
		{nasdaq, good, 1}, {nasdaq, Candle{Date: good.Date, Open: 1, Low: 1, High: 2, Close: 1}, 0},
		{nasdaq, Candle{Date: "2026-01-01", Open: 1, High: 1, Low: 1, Close: 1}, 1},
		{nasdaq, Candle{Date: "2025-12-30", Open: 1, High: 1, Low: 1, Close: 1}, 1},
		{yahoo, Candle{Date: k.To, Close: 1}, 2}, {cboe, Candle{Date: k.To, Close: 1}, 1},
		{yahoo, Candle{Date: k.To, Close: math.NaN()}, 1}, {yahoo, Candle{Date: k.To, Close: -1}, 1},
		{nasdaq, Candle{Date: k.To, Low: 1, High: math.Inf(1), Open: 2, Close: 2}, 1},
	} {
		k.feed = tc.feed
		if got := validate(k, []Candle{good, tc.extra}, now); len(got) != tc.count {
			t.Fatal(tc, got)
		}
	}
}
func TestGapRetryAndRateLimit(t *testing.T) {
	now := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	key := Range{"SPY", "2026-03-17", "2026-03-19"}
	n, y, b := 0, 0, 0
	c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.nasdaq.com":
			n++
			if n <= 4 {
				return primary(""), nil
			}
			return primary(row("03/17/2026", 101) + "," + row("03/19/2026", 103)), nil
		case "query1.finance.yahoo.com":
			y++
			if y == 2 {
				res := reply(429, "secret")
				res.Header.Set("Retry-After", "90")
				return res, nil
			}
			if y == 3 {
				return reply(200, `{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},"timestamp":[1773842400],"indicators":{"quote":[{"open":[102],"low":[102],"high":[102],"close":[102]}]}}]}}`), nil
			}
		case "cdn.cboe.com":
			b++
		}
		return reply(503, "private"), nil
	})
	chart := func() Series { return c.Chart(context.Background(), key, key.From, now) }
	for range 2 {
		r := chart()
		if r.ChartError() == nil || r.Failure != "upstream_error" || n != 4 || y != 1 || b != 1 {
			t.Fatal(r, n, y, b)
		}
	}
	now = now.Add(time.Minute)
	r := chart()
	if r.Coverage.Status != "partial" || r.Coverage.Gaps[0].Reason != "rate_limited" || r.Coverage.Gaps[0].RetryAt != now.Add(90*time.Second).Format(time.RFC3339) {
		t.Fatal(r)
	}
	now = now.Add(time.Minute)
	if r = chart(); y != 2 || r.Coverage.Status != "partial" {
		t.Fatal(y, r)
	}
	now = now.Add(31 * time.Second)
	if r = chart(); y != 3 || len(r.Candles) != 3 || r.Candles[1].Close != 102 || r.Source != "多来源" {
		t.Fatal(r, y)
	}
}

// A second caller must join the blocked load before the test releases it.
func waitForTwoSubscribers(t *testing.T, c *Client, feed string) {
	t.Helper()
	for until := time.Now().Add(2 * time.Second); ; {
		c.mu.Lock()
		n := 0
		for k, f := range c.flights {
			if k.feed == feed {
				n += f.waiters
			}
		}
		c.mu.Unlock()
		if n == 2 {
			return
		}
		if time.Now().After(until) {
			t.Fatalf("%s second subscriber did not arrive", feed)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestChartRetryRespectsAvailableSources(t *testing.T) {
	for _, tc := range []struct{ symbol, seconds string }{{"SPY", "600"}, {"SPX", "5"}} {
		t.Run(tc.symbol, func(t *testing.T) {
			now := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
			delay, err := time.ParseDuration(tc.seconds + "s")
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
				calls.Add(1)
				resp := reply(429, "")
				resp.Header.Set("Retry-After", tc.seconds)
				return resp, nil
			})
			key := Range{tc.symbol, "2026-03-19", "2026-03-19"}
			chart := func() Series { return c.Chart(context.Background(), key, key.From, now) }
			until := now.Add(delay)
			if v := chart(); v.Coverage.RetryAt != until.Format(time.RFC3339) || v.ChartError() == nil {
				t.Fatal(v)
			}
			count := calls.Load()
			now = until.Add(-time.Second)
			if v := chart(); v.Coverage.RetryAt != until.Format(time.RFC3339) || calls.Load() != count {
				t.Fatal(v, calls.Load())
			}
			now = until
			if v := chart(); calls.Load() != 2*count || v.Coverage.RetryAt != now.Add(delay).Format(time.RFC3339) {
				t.Fatal(v, calls.Load())
			}
		})
	}
}

func TestSharedVIXHistoryAcrossResearchModes(t *testing.T) {
	now := time.Date(2026, 12, 30, 22, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "cdn-api.cboe.com" {
			return nil, http.ErrNotSupported
		}
		calls.Add(1)
		select {
		case <-release:
			return reply(200, "DATE,OPEN,HIGH,LOW,CLOSE\n12/31/2025,19,20,18,19\n12/30/2026,20,21,19,20\n12/31/2026,21,22,20,21\n"), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	start := func(reference bool) chan Series {
		ch := make(chan Series, 1)
		go func() {
			_, vol := c.Research(ctx, now, nil, reference)
			ch <- vol
		}()
		return ch
	}
	ref, latest := start(true), start(false)
	waitForTwoSubscribers(t, c, vix)
	close(release)
	a, b := <-ref, <-latest
	if calls.Load() != 1 || len(a.Candles) != 1 || a.Coverage.Through != "2025-12-31" ||
		len(b.Candles) != 2 || b.Coverage.Through != "2026-12-30" || b.Candles[1].Close != 20 {
		t.Fatal(calls.Load(), a.Candles, b.Candles)
	}
}

func TestSharedRequestCancellation(t *testing.T) {
	now := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	key := Range{"SPY", "2026-03-19", "2026-03-19"}
	for _, all := range []bool{false, true} {
		var calls atomic.Int32
		started, release, stopped := make(chan struct{}), make(chan struct{}), make(chan struct{})
		c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
			if calls.Add(1) == 1 {
				close(started)
				select {
				case <-release:
				case <-r.Context().Done():
					close(stopped)
					return nil, r.Context().Err()
				}
			}
			return primary(row("03/19/2026", 102)), nil
		})
		request := func() (context.CancelFunc, chan Series) {
			ctx, stop := context.WithCancel(context.Background())
			ch := make(chan Series, 1)
			go func() { ch <- c.Chart(ctx, key, key.From, now) }()
			return stop, ch
		}
		stop, first := request()
		<-started
		cancel, second := request()
		waitForTwoSubscribers(t, c, nasdaq)
		stop()
		<-first
		if all {
			cancel()
			<-second
			select {
			case <-stopped:
			case <-time.After(time.Second):
				t.Fatal("abandoned request")
			}
		}
		close(release)
		if !all {
			if got := <-second; len(got.Candles) != 1 {
				t.Fatal(got)
			}
			cancel()
		}
		want := int32(1)
		if all {
			want++
		}
		if got := c.Chart(context.Background(), key, key.From, now); len(got.Candles) != 1 || calls.Load() != want {
			t.Fatal(got, calls.Load())
		}
	}
}

func TestPublicRequestBoundaries(t *testing.T) {
	now := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	var calls atomic.Int32
	client := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host != "api.nasdaq.com" {
			t.Errorf("unexpected fallback %s", r.URL.Host)
			return nil, http.ErrNotSupported
		}
		d, _ := time.Parse(time.DateOnly, r.URL.Query().Get("fromdate"))
		price, symbol := 100, "SPY"
		if strings.Contains(r.URL.Path, "MSFT") {
			price, symbol = 200, "MSFT"
		}
		return reply(200, `{"data":{"symbol":"`+symbol+`","tradesTable":{"rows":[`+row(d.Format("01/02/2006"), price+d.Day())+`]}}}`), nil
	})
	for _, tc := range []struct {
		symbol, date string
		price        float64
	}{
		{"SPY", "2026-03-17", 117}, {"SPY", "2026-03-18", 118}, {"MSFT", "2026-03-18", 218}, {"SPY", "2026-03-17", 117},
	} {
		k := Range{tc.symbol, tc.date, tc.date}
		got := client.Chart(context.Background(), k, k.From, now)
		if len(got.Candles) != 1 || got.Candles[0].Close != tc.price || got.Source != nasdaq {
			t.Fatal(tc, got)
		}
	}
	if calls.Load() != 3 {
		t.Fatal(calls.Load())
	}
}

func TestIndexHasNoEquityFallback(t *testing.T) {
	now := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "cdn.cboe.com" || !strings.HasSuffix(r.URL.Path, "/_XSP.json") {
			t.Errorf("invalid index request %s", r.URL.Path)
		}
		return reply(200, `{"symbol":"SPX","data":[{"date":"2026-03-19","open":"99","low":"98","high":"103","close":"100"}]}`), nil
	})
	k := Range{"XSP", "2026-03-19", "2026-03-19"}
	if got := c.Chart(context.Background(), k, k.From, now); got.ChartError() == nil || got.Failure != "wrong_symbol" {
		t.Fatal(got)
	}
}

func TestAttemptDiagnosticsAndRetryDate(t *testing.T) {
	now := time.Date(2026, 3, 20, 0, 0, 0, 0, time.UTC)
	var logs strings.Builder
	before := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(before)
	var calls atomic.Int32
	c := fixture(t, &now, func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.nasdaq.com":
			return reply(200, `{"data":{"symbol":"PRIVATE","tradesTable":{"rows":[]}}}`), nil
		case "query1.finance.yahoo.com":
			calls.Add(1)
			resp := reply(429, "PRIVATE_BODY")
			resp.Header.Set("Retry-After", now.Add(90*time.Second).Format(http.TimeFormat))
			return resp, nil
		default:
			return nil, errors.New("https://private.test/account=PRIVATE")
		}
	})
	key := Range{"PRIVATE", "2026-03-19", "2026-03-19"}
	for range 2 {
		result := c.Chart(context.Background(), key, key.From, now)
		if result.ChartError() == nil || strings.Contains(result.ChartError().Error(), "PRIVATE") || result.Coverage.Gaps[0].RetryAt != "2026-03-20T00:01:30Z" {
			t.Fatal(result)
		}
	}
	if calls.Load() != 1 {
		t.Fatal(calls.Load())
	}
	for _, want := range []string{"status=no_data", "status=rate_limited", "via=cache", "status=upstream_error", "gaps=1", "elapsed_ms="} {
		if !strings.Contains(logs.String(), want) {
			t.Fatal(want, logs.String())
		}
	}
	for _, secret := range []string{"PRIVATE", "https://", "account="} {
		if strings.Contains(logs.String(), secret) {
			t.Fatal("unsafe diagnostic")
		}
	}
}
