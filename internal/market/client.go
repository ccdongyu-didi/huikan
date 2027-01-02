package market

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

const (
	nasdaq      = "Nasdaq"
	yahoo       = "Yahoo Finance"
	cboe        = "Cboe"
	previous    = "Yahoo Finance 昨收"
	vix         = "Cboe VIX"
	retryWindow = 30 * time.Second
)

var errSymbol = errors.New("wrong_symbol")
var errInvalid = errors.New("invalid_response")

type responseError struct {
	status int
	retry  string
}

func (e responseError) Error() string { return http.StatusText(e.status) }
func httpFailure(r *http.Response) error {
	return responseError{r.StatusCode, r.Header.Get("Retry-After")}
}

type problem struct {
	reason string
	retry  time.Time
}

func classify(err error, now time.Time) problem {
	p := problem{"invalid_response", now.Add(retryWindow)}
	var resp responseError
	var network *url.Error
	switch {
	case errors.Is(err, context.Canceled):
		return problem{reason: "canceled"}
	case errors.Is(err, context.DeadlineExceeded):
		p.reason = "timeout"
	case errors.Is(err, errSymbol):
		p.reason = "wrong_symbol"
	case errors.As(err, &network):
		p.reason = "upstream_error"
	case errors.As(err, &resp):
		p.reason = "upstream_error"
		if resp.status == 429 {
			p = problem{"rate_limited", now.Add(time.Minute)}
			if n, e := strconv.ParseUint(resp.retry, 10, 32); e == nil && n > 0 {
				p.retry = now.Add(time.Duration(n) * time.Second)
			} else if t, e := http.ParseTime(resp.retry); e == nil && t.After(now) {
				p.retry = t
			}
		}
	}
	return p
}

// feed identifies both the data format and price basis (daily unadjusted,
// Cboe index, VIX history or the separately verified SPY previous close).
type requestKey struct {
	Range
	feed, class, cutoff string
}

func (k requestKey) limitKey() string {
	f := k.feed
	if f == previous {
		f = yahoo
	}
	return f + "/" + k.Symbol
}

func (k requestKey) ttl() time.Duration {
	switch k.feed {
	case nasdaq:
		return 30 * time.Minute
	case cboe:
		if k.class == "index" {
			return 30 * time.Minute
		}
		return 5 * time.Minute
	case previous:
		return retryWindow
	default:
		return 10 * time.Minute
	}
}

type observation struct {
	Candle
	acquired time.Time
	through  string
}
type response struct {
	rows    []observation
	checked time.Time
	problem
}
type flight struct {
	done    chan struct{}
	stop    context.CancelFunc
	waiters int
	result  response
}

// Client holds only immutable public observations. A workspace lookup, its
// caller's deadline and any subsequent persistence stay outside the flight.
type Client struct {
	http    *http.Client
	Clock   func() time.Time
	mu      sync.Mutex
	cache   map[requestKey]response
	limits  map[string]time.Time
	flights map[requestKey]*flight
}

func NewClient(h *http.Client) *Client {
	return &Client{http: h, Clock: time.Now, cache: make(map[requestKey]response), limits: make(map[string]time.Time), flights: make(map[requestKey]*flight)}
}

func (c *Client) Now() time.Time { return c.Clock().UTC() }

func (c *Client) load(ctx context.Context, k requestKey, started time.Time) response {
	client, closeClient := httpx.WithSystemProxy(ctx, c.http)
	defer closeClient()
	var rows []Candle
	var err error
	switch k.feed {
	case nasdaq:
		rows, err = fetchMarketCandles(ctx, client, k.Range, k.class)
	case yahoo:
		rows, err = fetchYahoo(ctx, client, k.Range)
	case cboe:
		rows, err = fetchCboeCandles(ctx, client, k.Range)
	case previous:
		var price float64
		price, err = fetchPrevious(ctx, client, k.To, started)
		rows = []Candle{{Date: k.To, Close: price}}
	case vix:
		var history []VIXClose
		history, err = loadVIX(ctx, client)
		for _, item := range history {
			rows = append(rows, Candle{Date: item.AsOf, Close: item.Value})
		}
	}
	out := response{checked: c.Now()}
	if err != nil {
		out.problem = classify(err, out.checked)
		return out
	}
	out.rows = validate(k, rows, started)
	return out
}

func validate(k requestKey, rows []Candle, started time.Time) []observation {
	through := calendar.CompletedSession(started)
	byDate := make(map[string]Candle, len(rows))
	for _, r := range rows {
		if r.Date < k.From || r.Date > min(k.To, k.cutoff, through) || !calendar.IsSession(r.Date) {
			continue
		}
		if prior, ok := byDate[r.Date]; ok && prior != r {
			byDate[r.Date] = Candle{}
			continue
		}
		byDate[r.Date] = r
	}
	result := make([]observation, 0, len(byDate))
	for _, r := range byDate {
		if !finite(r.Close) || r.Close <= 0 || ((k.feed == nasdaq || k.feed == cboe) && !completeCandle(r)) {
			continue
		}
		result = append(result, observation{r, started, through})
	}
	return result
}

// Report missing dates to the cache only for this caller. A close-only hit
// must not suppress a later retry for OHLC, or vice versa.
func (r response) fresh(k requestKey, now time.Time, need map[string]bool, ohlc bool) bool {
	if r.reason == "rate_limited" {
		return now.Before(r.retry)
	}
	if now.Before(r.retry) || now.Sub(r.checked) < retryWindow {
		return true
	}
	if now.Sub(r.checked) >= k.ttl() || len(r.rows) < len(need) {
		return false
	}
	n := 0
	for _, o := range r.rows {
		if need[o.Date] && (!ohlc || completeCandle(o.Candle)) && now.Sub(o.acquired) < k.ttl() {
			n++
		}
	}
	return n == len(need)
}

func (c *Client) request(ctx context.Context, k requestKey, need map[string]bool, ohlc bool) (response, string) {
	now := c.Now()
	k.cutoff = calendar.CompletedSession(now)
	if ctx.Err() != nil {
		return response{problem: classify(ctx.Err(), now)}, "skipped"
	}
	c.mu.Lock()
	old, ok := c.cache[k]
	// A throttled Yahoo feed must not supply an intraday fallback.
	if until := c.limits[k.limitKey()]; k.feed == previous && now.Before(until) {
		c.mu.Unlock()
		return response{problem: problem{"rate_limited", until}}, "cooldown"
	}
	if ok && old.fresh(k, now, need, ohlc) {
		c.mu.Unlock()
		return old, "cache"
	}
	if until := c.limits[k.limitKey()]; now.Before(until) {
		c.mu.Unlock()
		old.problem = problem{"rate_limited", until}
		return old, "cooldown"
	}
	f := c.flights[k]
	hit := "shared"
	if f == nil {
		if len(c.flights) >= 128 {
			c.mu.Unlock()
			old.problem = problem{"busy", now.Add(retryWindow)}
			return old, "busy"
		}
		upstream, stop := context.WithTimeout(context.Background(), 4*time.Second)
		f = &flight{done: make(chan struct{}), stop: stop}
		c.flights[k] = f
		hit = "network"
		go c.run(upstream, k, now, old, f)
	}
	f.waiters++
	c.mu.Unlock()
	select {
	case <-f.done:
		return f.result, hit
	case <-ctx.Done():
		c.mu.Lock()
		f.waiters--
		if f.waiters == 0 && c.flights[k] == f {
			delete(c.flights, k)
			f.stop()
		}
		c.mu.Unlock()
		old.problem = classify(ctx.Err(), c.Now())
		return old, hit
	}
}

func (c *Client) run(ctx context.Context, k requestKey, started time.Time, old response, f *flight) {
	defer f.stop()
	r := c.load(ctx, k, started)
	// A refresh may itself be partial. Keep the original timestamp of each
	// surviving row, including on a failed refresh.
	seen := make(map[string]bool, len(r.rows))
	for _, o := range r.rows {
		seen[o.Date] = true
	}
	for _, o := range old.rows {
		if !seen[o.Date] {
			r.rows = append(r.rows, o)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.flights[k] != f {
		return
	}
	delete(c.flights, k)
	if r.reason != "canceled" {
		if r.reason == "rate_limited" {
			for id, until := range c.limits {
				if !r.checked.Before(until) {
					delete(c.limits, id)
				}
			}
			if len(c.limits) >= 512 {
				var first string
				for id, due := range c.limits {
					if first == "" || due.Before(c.limits[first]) {
						first = id
					}
				}
				delete(c.limits, first)
			}
			id := k.limitKey()
			if c.limits[id].Before(r.retry) {
				c.limits[id] = r.retry
			}
		}
		var oldest requestKey
		n := 0
		for key, v := range c.cache {
			if key.feed == k.feed {
				n++
				if n == 1 || v.checked.Before(c.cache[oldest].checked) {
					oldest = key
				}
			}
		}
		if _, ok := c.cache[k]; !ok && n >= 48 {
			delete(c.cache, oldest)
		}
		c.cache[k] = r
	}
	f.result = r
	close(f.done)
}

func logAttempt(use string, k requestKey, r response, hit string, start time.Time) {
	status := r.reason
	if status == "" {
		status = "ok"
		if len(r.rows) == 0 {
			status = "no_data"
		}
	}
	log.Printf("market use=%s feed=%q range=%s..%s status=%s via=%s elapsed_ms=%d", use, k.feed, k.From, k.To, status, hit, time.Since(start).Milliseconds())
}
