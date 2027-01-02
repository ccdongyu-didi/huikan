package market

import (
	"context"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"huikan/internal/calendar"
)

type Origin struct {
	Source    string `json:"source"`
	Stale     bool   `json:"stale"`
	collected time.Time
}
type Gap struct {
	Date    string `json:"date"`
	Reason  string `json:"reason"`
	RetryAt string `json:"retryAt,omitempty"`
}
type Coverage struct {
	Status  string            `json:"status"`
	Through string            `json:"through,omitempty"`
	RetryAt string            `json:"retryAt,omitempty"`
	ByDate  map[string]Origin `json:"byDate"`
	Gaps    []Gap             `json:"gaps"`
}

func Summarize(dates []string, origins map[string]Origin, missing map[string]Gap) Coverage {
	out := Coverage{Status: "complete", ByDate: origins, Gaps: []Gap{}}
	for _, date := range dates {
		if origins[date].Source != "" {
			out.Through = date
			continue
		}
		g, ok := missing[date]
		if !ok {
			g = Gap{Date: date, Reason: "no_data"}
		}
		out.Gaps = append(out.Gaps, g)
	}
	switch {
	case len(dates) == 0:
		out.Status = "no_sessions"
	case len(out.Gaps) == len(dates):
		out.Status = "empty"
	case len(out.Gaps) > 0:
		out.Status = "partial"
	}
	return out
}

type Series struct {
	Candles  []Candle
	Source   string
	Stale    bool
	Coverage Coverage
	Failure  string
}
type candidate struct {
	observation
	Origin
	ttl time.Duration
}
type resolution struct {
	Series
	save  map[string]candidate
	notes []string
}

const (
	chart      = "chart"
	valuation  = "valuation"
	study      = "study"
	volatility = "vix"
)

func (c *Client) Chart(ctx context.Context, key Range, displayFrom string, now time.Time) Series {
	key.To = min(key.To, calendar.CompletedSession(now))
	return c.resolve(ctx, chart, key, calendar.Sessions(displayFrom, key.To), now).Series
}

func (c *Client) fetch(ctx context.Context, use, feed string, key Range, need map[string]bool, asOf time.Time) response {
	timeout := 4 * time.Second
	if (feed == nasdaq || feed == yahoo) && use != chart {
		timeout = 3 * time.Second
	}
	if feed == yahoo && (use == chart || use == study) {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	get := func(key Range, class string) response {
		start := time.Now()
		k := requestKey{Range: key, feed: feed, class: class}
		// Cboe sends the entire file for a ticker, independent of the caller's
		// date window. Clip each subscriber separately after the shared load.
		if feed == cboe || feed == vix {
			k.From = "0001-01-01"
			k.To = calendar.CompletedSession(asOf)
		} else if feed == yahoo {
			// Do not split equivalent requests on leading non-trading days.
			if dates := calendar.Sessions(key.From, key.To); len(dates) > 0 {
				k.From = dates[0]
			}
		}
		r, hit := c.request(ctx, k, need, use == chart)
		k.Range = key
		logAttempt(use, k, r, hit, start)
		return r
	}
	if feed != nasdaq {
		class := "daily"
		if Source(key.Symbol) == cboe {
			class = "index"
		}
		return get(key, class)
	}
	classes := []string{"stocks", "etf"}
	switch key.Symbol {
	case "SPY", "QQQ", "IWM", "DIA", "VOO", "VTI", "IVV", "TLT", "GLD":
		classes[0], classes[1] = classes[1], classes[0]
	}
	standard := RecentSPY(asOf)
	standard.Symbol = key.Symbol
	ranges := []Range{key}
	if use != study && key != standard && key.To >= standard.From && key.To <= standard.To {
		ranges = append(ranges, standard)
	}
	var best response
	var failed problem
	empty := false
	for i, span := range ranges {
		if i > 0 && !empty {
			break
		}
		for _, class := range classes {
			r := get(span, class)
			if r.reason != "" {
				failed = r.problem
			} else if len(r.rows) == 0 {
				empty = true
				if len(best.rows) == 0 {
					best = r // retain the original check time on an empty cache hit
				}
			}
			if len(r.rows) > 0 {
				best = r
				if r.reason == "" {
					return r
				}
			}
			if r.reason == "rate_limited" || ctx.Err() != nil {
				break
			}
		}
		if failed.reason == "rate_limited" || ctx.Err() != nil {
			break
		}
	}
	best.problem = failed
	return best
}

// Nasdaq returns at most 350 sessions. Stop on failure or throttling, and
// leave any remaining dates for the next feed or scheduled retry.
func (c *Client) nasdaqHistory(ctx context.Context, span Range, need map[string]bool, asOf time.Time) response {
	dates := calendar.Sessions(span.From, span.To)
	var result response
	for len(dates) > 0 {
		n := max(0, len(dates)-350)
		batch := dates[n:]
		dates = dates[:n]
		subset := make(map[string]bool)
		for _, d := range batch {
			if need[d] {
				subset[d] = true
			}
		}
		if len(subset) == 0 {
			continue
		}
		key := Range{"SPY", batch[0], batch[len(batch)-1]}
		part := c.fetch(ctx, study, nasdaq, key, subset, asOf)
		result.rows = append(result.rows, part.rows...)
		result.checked, result.problem = part.checked, part.problem
		if part.reason != "" || len(part.rows) == 0 || ctx.Err() != nil {
			break
		}
	}
	return result
}

func reasonText(code string) string {
	switch code {
	case "rate_limited":
		return "请求受限（HTTP 429）"
	case "timeout":
		return "请求超时"
	case "wrong_symbol":
		return "标的不符"
	case "invalid_response":
		return "响应无效"
	case "incomplete_ohlc":
		return "日线四价不全"
	case "no_data", "":
		return "暂无当日收盘价"
	default:
		return "请求失败"
	}
}

func (c *Client) resolve(ctx context.Context, use string, key Range, dates []string, asOf time.Time) resolution {
	key.To = min(key.To, calendar.CompletedSession(asOf))
	out := resolution{Series: Series{Candles: []Candle{}, Source: Source(key.Symbol)}}
	if use == valuation {
		out.save = make(map[string]candidate)
	}
	need := make(map[string]bool, len(dates))
	for _, d := range dates {
		if key.From <= d && d <= key.To {
			need[d] = true
		}
	}
	chosen, stale := map[string]candidate{}, map[string]candidate{}
	missing := map[string]Gap{}
	// The chart may use one extra bar for its first daily change. An older
	// prefetch is never a substitute, even when it is the last row available.
	var priorSession string
	if use == chart && len(dates) > 0 && key.From < dates[0] {
		first, _ := time.Parse(time.DateOnly, dates[0])
		priorSession = calendar.PreviousSession(first).Format(time.DateOnly)
	}
	var firstRetry time.Time
	feeds := []string{nasdaq, yahoo, cboe}
	if Source(key.Symbol) == cboe {
		feeds = []string{cboe}
	}
	if use == study {
		// Yahoo supplies the long raw-close series. Nasdaq limits a response
		// to 350 rows. Prefer the full Cboe file before paging large gaps.
		feeds = []string{yahoo, nasdaq, cboe}
		if len(dates) > 350 {
			feeds = []string{yahoo, cboe, nasdaq}
		}
	}
	if use == volatility {
		feeds = []string{vix}
	}
	if use == valuation && key.Symbol == "SPY" && key.To == calendar.CompletedSession(asOf) {
		feeds = append(feeds, previous)
	}
	for i, feed := range feeds {
		if len(need) == 0 {
			break
		}
		span := key
		// Prefetch only on the first request. Valuations intentionally retain
		// their whole lookback for later local historical candidates.
		if i > 0 && use != valuation {
			span.From, span.To = key.To, key.From
			for d := range need {
				span.From = min(span.From, d)
				span.To = max(span.To, d)
			}
		}
		if feed == previous {
			span.From = span.To
		}
		if ctx.Err() != nil {
			out.Failure = classify(ctx.Err(), c.Now()).reason
			for d := range need {
				if missing[d].Reason != "rate_limited" {
					missing[d] = Gap{Date: d, Reason: out.Failure}
				}
			}
			out.notes = append(out.notes, "请求超时")
			break
		}
		var r response
		if use == study && feed == nasdaq {
			r = c.nasdaqHistory(ctx, span, need, asOf)
		} else {
			r = c.fetch(ctx, use, feed, span, need, asOf)
		}
		ttl := requestKey{feed: feed}.ttl()
		if Source(key.Symbol) == cboe {
			ttl = 30 * time.Minute
		}
		now := c.Now()
		// Every remaining gap was attempted on this feed. Keep the earliest
		// eligible retry separate from the source-specific diagnostic below.
		retry := r.retry
		if retry.IsZero() && !r.checked.IsZero() {
			retry = r.checked.Add(retryWindow)
		}
		if !retry.IsZero() && (firstRetry.IsZero() || retry.Before(firstRetry)) {
			firstRetry = retry
		}
		last := ""
		for _, o := range r.rows {
			d := o.Date
			if d < span.From || d > min(span.To, o.through) {
				continue
			}
			last = max(last, d)
			if use == chart && !completeCandle(o.Candle) {
				if need[d] {
					missing[d] = Gap{d, "incomplete_ohlc", r.checked.Add(retryWindow).Format(time.RFC3339)}
				}
				continue
			}
			x := candidate{o, Origin{Source: feed, Stale: now.Sub(o.acquired) >= ttl, collected: o.acquired}, ttl}
			if use == valuation && !x.Stale && out.save[d].Source == "" {
				out.save[d] = x
			}
			if !need[d] && !(i == 0 && d == priorSession) {
				continue
			}
			if x.Stale {
				if stale[d].Source == "" {
					stale[d] = x
				}
				continue
			}
			chosen[d] = x
			delete(need, d)
		}
		if len(need) == 0 {
			break
		}
		if r.reason != "" {
			if out.Failure != "rate_limited" {
				out.Failure = r.reason
			}
			out.notes = append(out.notes, feed+" "+reasonText(r.reason))
		} else if last != "" && last < key.To {
			out.notes = append(out.notes, feed+" 仅到 "+last)
		} else {
			out.notes = append(out.notes, feed+" 暂无当日收盘价")
		}
		for d := range need {
			if missing[d].Reason == "rate_limited" || missing[d].Reason == "incomplete_ohlc" || (missing[d].Reason != "" && r.reason == "") {
				continue
			}
			code := r.reason
			if code == "" {
				code = "no_data"
			}
			g := Gap{Date: d, Reason: code}
			if !retry.IsZero() {
				g.RetryAt = retry.Format(time.RFC3339)
			}
			missing[d] = g
		}
	}
	for d, x := range stale {
		if chosen[d].Source == "" {
			chosen[d] = x
		}
	}
	origins := map[string]Origin{}
	source := ""
	for _, d := range dates {
		if x, ok := chosen[d]; ok {
			origins[d] = x.Origin
			if source == "" {
				source = x.Source
			} else if source != x.Source {
				source = "多来源"
			}
		}
	}
	out.Coverage = Summarize(dates, origins, missing)
	if len(out.Coverage.Gaps) > 0 && !firstRetry.IsZero() {
		out.Coverage.RetryAt = firstRetry.Format(time.RFC3339)
	}
	if source != "" {
		out.Source = source
		for _, x := range chosen {
			out.Candles = append(out.Candles, x.Candle)
			out.Stale = out.Stale || x.Stale
		}
		sort.Slice(out.Candles, func(i, j int) bool { return out.Candles[i].Date < out.Candles[j].Date })
	}
	log.Printf("market use=%s range=%s..%s status=%s gaps=%d stale=%t", use, key.From, key.To, out.Coverage.Status, len(out.Coverage.Gaps), out.Stale)
	return out
}

func (s Series) ChartError() error {
	if s.Coverage.Status != "empty" || s.Failure == "" {
		return nil
	}
	return fmt.Errorf("暂时无法获取日线，%s，请稍后重试", reasonText(s.Failure))
}

func (r resolution) missingPrice(symbol, date string) error {
	return fmt.Errorf("缺少 %s 的 %s 收盘价（%s）", date, symbol, strings.Join(r.notes, "，"))
}
