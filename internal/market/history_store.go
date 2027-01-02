package market

import (
	"context"
	"strings"
	"time"

	"huikan/internal/calendar"
)

type historyRow struct {
	symbol, date string
	price        float64
	origin       Origin
}

func (h *History) readStored(ctx context.Context, now time.Time, target string) (HistorySnapshot, error) {
	out := HistorySnapshot{Through: target, Days: map[string]Day{}, SPY: Coverage{ByDate: map[string]Origin{}}, VIX: Coverage{ByDate: map[string]Origin{}}}
	if h.db == nil {
		return out, nil
	}
	rows, err := h.db.QueryContext(ctx, `SELECT symbol,session,close,source,acquired_ms FROM signal_daily WHERE session BETWEEN ? AND ?`, HistoryStart, target)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	sessions := map[string]bool{}
	for _, date := range calendar.Sessions(HistoryStart, target) {
		sessions[date] = true
	}
	cutoffs := map[int64]string{}
	for rows.Next() {
		var r historyRow
		var ms int64
		if err := rows.Scan(&r.symbol, &r.date, &r.price, &r.origin.Source, &ms); err != nil {
			return out, err
		}
		r.origin.collected = time.UnixMilli(ms)
		if cutoffs[ms] == "" {
			cutoffs[ms] = calendar.CompletedSession(r.origin.collected)
		}
		if !sessions[r.date] || cutoffs[ms] < r.date || r.origin.collected.After(now) || !r.valid() {
			continue
		}
		out.put(r.symbol, r.date, r.price, r.origin)
	}
	return out, rows.Err()
}

func (r historyRow) valid() bool {
	if !finite(r.price) || r.price <= 0 || r.origin.Stale || r.origin.collected.IsZero() {
		return false
	}
	if r.symbol == "VIX" {
		return r.origin.Source == vix
	}
	return r.symbol == "SPY" && (r.origin.Source == nasdaq || r.origin.Source == yahoo || r.origin.Source == cboe)
}

// Series contains only requested, validated sessions. Do not persist any
// stale fallbacks or synthesize acquisition timestamps when replaying them.
func historyRows(spy, vol Series) []historyRow {
	var rows []historyRow
	add := func(symbol string, series Series) {
		for _, c := range series.Candles {
			r := historyRow{symbol, c.Date, c.Close, series.Coverage.ByDate[c.Date]}
			if r.valid() {
				rows = append(rows, r)
			}
		}
	}
	add("SPY", spy)
	add("VIX", vol)
	return rows
}

func (h *History) save(ctx context.Context, rows []historyRow) error {
	// The full series has 13,000+ rows. Bind every value, in bounded
	// batches, so restoring an empty installation needs few round trips.
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	const insert = `INSERT INTO signal_daily(symbol,session,close,source,acquired_ms) VALUES (?,?,?,?,?)`
	// Only holes and rows rejected by readStored reach this write. A
	// replacement repairs invalid observations instead of keeping them forever.
	const upsert = ` AS incoming ON DUPLICATE KEY UPDATE close=incoming.close,source=incoming.source,acquired_ms=incoming.acquired_ms`
	for len(rows) > 0 {
		n := min(200, len(rows))
		args := make([]any, 0, n*5)
		for _, r := range rows[:n] {
			args = append(args, r.symbol, r.date, r.price, r.origin.Source, r.origin.collected.UnixMilli())
		}
		if _, err := tx.ExecContext(ctx, insert+strings.Repeat(",(?,?,?,?,?)", n-1)+upsert, args...); err != nil {
			return err
		}
		rows = rows[n:]
	}
	return tx.Commit()
}
