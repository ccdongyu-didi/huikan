package ingestion

import (
	"context"
	"database/sql"
	"slices"
	"time"

	"huikan/internal/calendar"
)

var scheduleWindows = []string{"01:30", "03:30", "05:30", "08:30"}

type syncWindow struct {
	Key, Day, Target, Week string
	Next, Weekly           time.Time
}

func windowAt(at time.Time) syncWindow {
	loc := calendar.NewYork()
	now := at.In(loc)
	var w syncWindow
	for i := -1; i <= 1; i++ {
		d := now.AddDate(0, 0, i)
		for n, h := range []int{1, 3, 5, 8} {
			slot := time.Date(d.Year(), d.Month(), d.Day(), h, 30, 0, 0, loc)
			if slot.After(now) {
				if w.Next.IsZero() {
					w.Next = slot
				}
				continue
			}
			w.Day = d.Format(time.DateOnly)
			w.Key = w.Day + "/" + scheduleWindows[n]
		}
	}
	yesterday := shiftDay(w.Day, -1)
	w.Target = ibkrPositionTarget(yesterday, yesterday)
	sunday := now.AddDate(0, 0, -int(now.Weekday()))
	audit := time.Date(sunday.Year(), sunday.Month(), sunday.Day(), 5, 30, 0, 0, loc)
	if audit.After(now) {
		audit = audit.AddDate(0, 0, -7)
	}
	w.Week = audit.Format(time.DateOnly)
	w.Weekly = audit.AddDate(0, 0, 7)
	return w
}

func datesFor(kind, from, to string) []string {
	if kind == "positions" || kind == "nav" {
		return calendar.Sessions(from, to)
	}
	var out []string
	for d := from; d != "" && d <= to; d = shiftDay(d, 1) {
		out = append(out, d)
	}
	return out
}

func weekStart(kind, target string) string {
	if kind != "positions" {
		return shiftDay(target, -29)
	}
	dates := calendar.Sessions(shiftDay(target, -70), target)
	return dates[max(0, len(dates)-30)]
}

func receiptBounds(proof reportProof) (first, last string) {
	for _, rs := range proof.Periods {
		if len(rs) == 0 {
			return "", ""
		}
		first = max(first, rs[0].From)
		if end := rs[len(rs)-1].To; last == "" || end < last {
			last = end
		}
	}
	return
}

// Registration and the unresolved set are persisted together. Even if the
// service was offline, no intermediate session depends on having a run ID.
func (w *scheduleWork) register(kind string, scope reportProof, created time.Time, win syncWindow) {
	first, last := receiptBounds(scope)
	base := windowAt(created).Target
	if w.Week == "" {
		w.Week = windowAt(created).Week
	}
	start := shiftDay(w.Registered, 1)
	if w.Registered == "" {
		w.Applicable = base
		if first != "" {
			w.Applicable = min(first, base)
		}
		start = base
		if kind != "positions" {
			start = incrementalFlexStart(last, base)
		}
		w.Through = last
	}
	if win.Target > w.Registered {
		w.Target = win.Target
		w.Cutoff = win.Target
		// On a delayed first run the last open session and the request cutoff
		// can differ. Never create new work just because another weekend day passed.
		if kind != "positions" && w.Through < win.Target {
			w.Cutoff = shiftDay(win.Day, -1)
			if kind != "nav" {
				w.Target = w.Cutoff
			}
		}
		w.From = max(w.Applicable, incrementalFlexStart(w.Through, w.Cutoff))
		w.Registered = w.Target
	}
	if win.Week > w.Week {
		start = min(start, weekStart(kind, win.Target))
		w.Week = win.Week
	}
	if start < w.Applicable {
		if w.ReviewFrom == "" || w.ReviewFrom > start {
			w.ReviewFrom = start
		}
		start = w.Applicable
	}
	for _, day := range datesFor(kind, start, w.Target) {
		if w.Days[day] == nil {
			w.Days[day] = &dueDay{}
		}
	}
	// Recheck the latest day even if another operation has removed a row.
	if w.Target != "" && w.Days[w.Target] == nil {
		w.Days[w.Target] = &dueDay{}
	}
}

func containsDay(periods []calendar.Range, day string) bool {
	_, ok := slices.BinarySearchFunc(periods, day, func(r calendar.Range, v string) int {
		if r.To < v {
			return -1
		}
		if r.From > v {
			return 1
		}
		return 0
	})
	return ok
}

// Read exact facts and their originating query in the same transaction.
// A summary's min/max cannot prove an intervening session.
func (w *scheduleWork) reconcile(ctx context.Context, tx *sql.Tx, kind string, scope reportProof, snap flexSnapshot) error {
	proof, err := readProof(ctx, tx, kind)
	if err != nil {
		return err
	}
	if !compatible(scope, proof) || scope.Scope != snap.scopeKey(kind) {
		return errFlexScope
	}
	// A later verified manual import can establish an earlier applicable date.
	// Keep unknown periods separate from the queue until every subject is known.
	if first, _ := receiptBounds(proof); first != "" && first < w.Applicable {
		if w.ReviewFrom != "" {
			for _, date := range datesFor(kind, max(w.ReviewFrom, first), shiftDay(w.Applicable, -1)) {
				if w.Days[date] == nil {
					w.Days[date] = &dueDay{}
				}
			}
		}
		w.Applicable = first
	}
	var archive map[string][]tradeCoverage
	if kind == "trades" {
		a, err := readBackfill(ctx, tx)
		if err != nil {
			return err
		}
		if a != nil && a.ConfigKey == flexTradeKey(snap.credentials(kind)) {
			coverage := tradeArchiveCoverage(a)
			if sameTradeAccounts(coverage, proof.Subjects) {
				archive = coverage
			}
		}
	}
	for _, day := range w.Days {
		day.Missing = nil
	}
	w.Through = ""
	w.Actual = nil
	for i, acct := range proof.Subjects {
		var periods []calendar.Range
		var rows *sql.Rows
		switch kind {
		case "nav":
			rows, err = tx.QueryContext(ctx, "SELECT report_date,report_date FROM ibkr_daily_nav WHERE account=? AND currency=? AND report_date<=? ORDER BY report_date", acct.Account, acct.Currency, w.Target)
		case "cash":
			rows, err = tx.QueryContext(ctx, "SELECT first_day,last_day FROM ibkr_cash_flow_periods WHERE account=? AND currency=? AND first_day<=? ORDER BY first_day", acct.Account, acct.Currency, w.Target)
		case "positions":
			rows, err = tx.QueryContext(ctx, "SELECT report_date,report_date FROM pmcc_position_days WHERE account=? AND report_date<=? ORDER BY report_date", acct.Account, w.Target)
		case "trades":
			for _, c := range archive[acct.Account] {
				periods = append(periods, c.Dates)
			}
		}
		if err != nil {
			return err
		}
		if rows != nil {
			for rows.Next() {
				var r calendar.Range
				if err = rows.Scan(&r.From, &r.To); err != nil {
					rows.Close()
					return err
				}
				periods = append(periods, r)
			}
			err = rows.Err()
			rows.Close()
			if err != nil {
				return err
			}
		}
		periods = mergePeriods(periods)
		// The archive itself binds the query and the full account interval.
		valid := func(d string) bool {
			return containsDay(periods, d) && (kind == "trades" || containsDay(proof.Periods[i], d))
		}
		for d, g := range w.Days {
			if !valid(d) {
				g.Missing = append(g.Missing, acct)
			}
		}
		var latest string
		for j := len(periods) - 1; j >= 0 && latest == ""; j-- {
			day := min(w.Target, periods[j].To)
			if day >= periods[j].From && valid(day) {
				latest = day
			}
			if kind == "cash" && latest == "" {
				for _, r := range proof.Periods[i] {
					end := min(day, r.To)
					if end >= max(periods[j].From, r.From) {
						latest = max(latest, end)
					}
				}
			}
		}
		actual := ScheduleActual{AccountCurrency: acct}
		if latest != "" {
			actual.Through = &latest
		}
		w.Actual = append(w.Actual, actual)
		if i == 0 || latest < w.Through {
			w.Through = latest
		}
	}
	for d, g := range w.Days {
		if len(g.Missing) == 0 {
			delete(w.Days, d)
		}
	}
	return nil
}

func sooner(candidate, current int64) bool {
	return candidate != 0 && (current == 0 || candidate < current)
}

func (w *scheduleWork) choose(kind string, history bool, now time.Time, win syncWindow) (calendar.Range, *dueDay) {
	var day string
	for d, g := range w.Days {
		if history != (d < w.Target) || g.Next > now.Unix() || g.Window == win.Key && g.Count >= 4 {
			continue
		}
		// A newly discovered weekly gap must not displace an overdue retry.
		if day == "" || sooner(g.Next, w.Days[day].Next) || g.Next == w.Days[day].Next && d < day {
			day = d
		}
	}
	if day == "" {
		return calendar.Range{}, nil
	}
	g := w.Days[day]
	r := calendar.Range{From: day, To: day}
	if kind != "positions" {
		if !history {
			r.To = max(day, w.Cutoff)
			r.From = max(shiftDay(r.To, -364), w.From)
		} else {
			end := shiftDay(day, 364)
			if g.Window == win.Key && g.Request.From == day {
				end = min(end, g.Request.To)
			}
			for to := shiftDay(day, 1); to < w.Target && to <= end; to = shiftDay(to, 1) {
				if kind == "nav" && !calendar.IsSession(to) {
					continue
				}
				next := w.Days[to]
				if next == nil || next.Next > now.Unix() || next.Window == win.Key && next.Count >= 4 {
					break
				}
				r.To = to
			}
		}
	}
	return r, g
}
