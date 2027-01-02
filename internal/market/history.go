package market

import (
	"context"
	"database/sql"
	"log"
	"maps"
	"sync"
	"time"

	"huikan/internal/calendar"
)

// History is shared by the server, never by a member's workspace or
// research settings. A published snapshot is immutable. Each report copies
// its own days before joining the bundled fallback or clipping its range.
type History struct {
	client   *Client
	db       *sql.DB
	mu       sync.Mutex
	head     HistorySnapshot
	active   chan struct{}
	retry    time.Duration
	eligible time.Time
}

type HistorySnapshot struct {
	Days     map[string]Day
	SPY, VIX Coverage
	Through  string
	Next     time.Time
	Pending  bool
	Warning  string
}

func NewHistory(client *Client, db *sql.DB) *History {
	return &History{client: client, db: db}
}

// Maintain starts immediately, then wakes at the next actual close, or
// sooner to repair a partial run. No user visits or IBKR jobs are required.
func (h *History) Maintain(ctx context.Context) {
	for ctx.Err() == nil {
		s := h.Read(ctx, h.client.Now(), true)
		timer := time.NewTimer(max(time.Second, s.Next.Sub(h.client.Now())))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

func (h *History) current() HistorySnapshot {
	h.mu.Lock()
	defer h.mu.Unlock()
	s := h.head
	s.Pending = h.active != nil
	return s
}

// Read coalesces only the server-wide public sync. An offline read returns
// immediately; callers waiting on a sync can leave without canceling it.
func (h *History) Read(ctx context.Context, now time.Time, online bool) HistorySnapshot {
	if !online || ctx.Err() != nil {
		return h.current()
	}
	target := calendar.CompletedSession(now)
	h.mu.Lock()
	for h.active != nil {
		done := h.active
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return h.current()
		case <-done:
		}
		// A pre-close sync cannot satisfy a post-close request.
		h.mu.Lock()
	}
	prev := h.head
	if prev.Through >= target && now.Before(h.eligible) {
		h.mu.Unlock()
		return prev
	}
	h.active = make(chan struct{})
	h.mu.Unlock()

	next := h.refresh(ctx, now, target, prev)
	h.mu.Lock()
	if ctx.Err() == nil {
		next.Next = calendar.NextClose(now)
		h.eligible = next.Next
		if next.Warning != "" || len(next.SPY.Gaps)+len(next.VIX.Gaps) > 0 || next.hasStale() {
			if prev.Through != target || len(next.SPY.ByDate)+len(next.VIX.ByDate) > len(prev.SPY.ByDate)+len(prev.VIX.ByDate) {
				h.retry = 0
			}
			h.retry = min(15*time.Minute, max(time.Minute, h.retry*2))
			// Scheduled attempts back off. Explicit refreshes can retry
			// earlier, subject to the per-feed rate limit in the client.
			completed := h.client.Now()
			h.eligible = completed.Add(retryWindow)
			if due := completed.Add(h.retry); due.Before(next.Next) {
				next.Next = due
			}
		} else {
			h.retry = 0
		}
		h.head = next
	}
	close(h.active)
	h.active = nil
	result := h.head
	h.mu.Unlock()
	return result
}

func (s HistorySnapshot) hasStale() bool {
	for _, coverage := range []Coverage{s.SPY, s.VIX} {
		for _, o := range coverage.ByDate {
			if o.Stale {
				return true
			}
		}
	}
	return false
}

func (h *History) refresh(ctx context.Context, now time.Time, target string, prev HistorySnapshot) HistorySnapshot {
	loaded, err := h.readStored(ctx, now, target)
	if err != nil {
		log.Printf("market use=history status=read_failed: %v", err)
		prev.Through = target
		prev.Warning = "公共行情库暂不可读，保留上次可用行情，稍后自动重试"
		return prev
	}
	if prev.Days == nil && len(loaded.Days) > 0 {
		// Serve the last committed snapshot while fetching new sessions.
		h.mu.Lock()
		h.head = loaded
		h.mu.Unlock()
		// Readers may retain that snapshot after the request completes.
		loaded.Days = maps.Clone(loaded.Days)
		loaded.SPY.ByDate = maps.Clone(loaded.SPY.ByDate)
		loaded.VIX.ByDate = maps.Clone(loaded.VIX.ByDate)
	}
	spy, vol := h.client.Research(ctx, now, loaded.Days, false)
	fresh := historyRows(spy, vol)
	if len(fresh) > 0 && h.db != nil {
		err = h.save(ctx, fresh)
		if err != nil {
			log.Printf("market use=history status=save_failed: %v", err)
			loaded.Warning = "本次公开行情未能保存，稍后自动重试"
		}
	}
	for _, p := range []struct {
		symbol   string
		series   Series
		coverage *Coverage
	}{{"SPY", spy, &loaded.SPY}, {"VIX", vol, &loaded.VIX}} {
		for _, c := range p.series.Candles {
			loaded.put(p.symbol, c.Date, c.Close, p.series.Coverage.ByDate[c.Date])
		}
		p.coverage.Gaps = p.series.Coverage.Gaps
	}
	return loaded
}

func (s *HistorySnapshot) put(symbol, date string, price float64, o Origin) {
	day := s.Days[date]
	day.Date = date
	if symbol == "SPY" {
		day.Close = &price
		s.SPY.ByDate[date] = o
	} else {
		day.VIX = &price
		s.VIX.ByDate[date] = o
	}
	s.Days[date] = day
}
