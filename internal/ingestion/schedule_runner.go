package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"huikan/internal/calendar"
)

type ScheduledRun struct {
	Kind    string         `json:"report"`
	Origin  string         `json:"origin"`
	Status  string         `json:"status"`
	Range   calendar.Range `json:"range"`
	Target  string         `json:"target"`
	Through string         `json:"through,omitempty"`
	Error   string         `json:"error,omitempty"`
}

type scheduleRunner struct {
	s     *Service
	ctx   context.Context
	id    string
	plan  schedulePlan
	snap  flexSnapshot
	guard func(func() error) error
	now   func() time.Time
	win   syncWindow
	next  time.Time
}

func (r *scheduleRunner) earlier(t time.Time) {
	if t.Before(r.next) {
		r.next = t
	}
}

// guard is provided by workbench. Its short critical section is shared with
// revocation and never spans an HTTP request, polling delay or retry wait.
func (s *Service) RunSchedule(ctx context.Context, id string, now func() time.Time, guard func(func() error) error) (time.Time, error) {
	at := now()
	win := windowAt(at)
	r := scheduleRunner{s: s, ctx: ctx, id: id, guard: guard, now: now, win: win, next: win.Next}
	var err error
	r.plan, err = readPlan(ctx, s.db, id, s.flex.binding)
	if err != nil {
		return r.next, err
	}
	s.flex.mu.Lock()
	r.snap, err = s.readFlex(ctx)
	s.flex.scheduled++
	s.flex.mu.Unlock()
	defer func() { s.flex.mu.Lock(); s.flex.scheduled--; s.flex.mu.Unlock() }()
	if err != nil || r.snap.state != "connected" {
		return r.next, nil
	}
	// Give every latest item a turn before spending capacity on old days.
	for _, history := range []bool{false, true} {
		for _, kind := range flexKinds {
			scope, ok := r.plan.Reports[kind]
			if !ok {
				continue
			}
			if err = ctx.Err(); err != nil {
				return r.next, err
			}
			if windowAt(now()).Key != win.Key {
				return now(), nil
			}
			unlock, busy := s.lockIBKRReport(kind)
			if busy != nil {
				r.earlier(now().Add(time.Minute))
				continue
			}
			err = r.process(kind, scope, history)
			unlock()
			if err != nil {
				return r.next, err
			}
		}
	}
	return r.next, nil
}

func (r *scheduleRunner) transact(kind string, w *scheduleWork, fn func(*sql.Tx, *TradeChanges) error) error {
	return r.guard(func() error {
		tx, err := r.s.db.BeginTx(r.ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		changes, err := r.s.startReview(r.ctx, tx, kind)
		if err != nil {
			return err
		}
		if _, err = readPlan(r.ctx, tx, r.id, r.s.flex.binding); err != nil {
			return err
		}
		cfg, err := readFlexRecord(r.ctx, tx)
		if err != nil {
			return err
		}
		if cfg.revision != r.snap.revision || cfg.state != "connected" {
			return errFlexScope
		}
		if err = fn(tx, changes); err != nil {
			return err
		}
		if err = saveWork(r.ctx, tx, r.id, kind, *w); err != nil {
			return err
		}
		if err := finishReview(changes); err != nil {
			return err
		}
		return tx.Commit()
	})
}

func (r *scheduleRunner) check(kind string, scope reportProof) error {
	return r.guard(func() error {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		if windowAt(r.now()).Key != r.win.Key {
			return context.DeadlineExceeded
		}
		if _, err := readPlan(r.ctx, r.s.db, r.id, r.s.flex.binding); err != nil {
			return err
		}
		cfg, err := r.s.readFlex(r.ctx)
		if err != nil || cfg.revision != r.snap.revision || cfg.scopeKey(kind) != scope.Scope {
			return errFlexScope
		}
		proof, err := readProof(r.ctx, r.s.db, kind)
		if err != nil {
			return err
		}
		if !compatible(scope, proof) {
			return errFlexScope
		}
		return nil
	})
}

func (r *scheduleRunner) fetch(kind string, scope reportProof, dates calendar.Range) ([]byte, error) {
	check := func() error { return r.check(kind, scope) }
	if err := check(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithValue(r.ctx, outboundCheck{}, check), 50*time.Second)
	defer cancel()
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	fetch := r.s.FetchReport
	if fetch == nil {
		fetch = downloadFlexReport
	}
	return fetch(ctx, r.snap.credentials(kind), from, to)
}

func (r *scheduleRunner) saveAttempt(tx *sql.Tx, ref RunRef, run ScheduledRun) error {
	raw, err := json.Marshal(struct {
		ScheduledRun
		Keys map[string]string `json:"scopeKeys"`
	}{run, map[string]string{run.Kind: r.snap.scopeKey(run.Kind)}})
	if err != nil {
		return err
	}
	return saveIBKRRun(r.ctx, tx, ref, "scheduled", raw)
}

func (r *scheduleRunner) process(kind string, scope reportProof, history bool) (result error) {
	w, err := readWork(r.ctx, r.s.db, r.id, kind)
	if err != nil {
		return err
	}
	now := r.now()
	var dates calendar.Range
	var ref RunRef
	var run ScheduledRun
	err = r.transact(kind, &w, func(tx *sql.Tx, changes *TradeChanges) error {
		w.register(kind, scope, r.plan.Created, r.win)
		if w.Running != "" {
			// A running attempt left by a crash has already used a request slot.
			if g := w.Days[w.Running]; g != nil && g.Ref.ID != "" {
				if e := pauseScheduledAttempts(r.ctx, tx, g.Ref); e != nil {
					return e
				}
			}
			w.Running = ""
		}
		if w.FailedRevision != 0 && w.FailedRevision != r.snap.revision {
			w.Paused = ""
			w.FailedRevision = 0
		}
		if e := w.reconcile(r.ctx, tx, kind, scope, r.snap); e != nil {
			if !errors.Is(e, errFlexScope) {
				return e
			}
			w.Paused = changedScope
			w.FailedRevision = 0
		}
		if w.Paused != "" {
			return nil
		}
		var g *dueDay
		dates, g = w.choose(kind, history, now, r.win)
		if g == nil {
			return nil
		}
		origin := "scheduled"
		target := w.Target
		if history {
			origin = "compensation"
			target = dates.From
		} else if g.Ref.ID != "" {
			origin = "retry"
		}
		if g.Window != r.win.Key {
			g.Count = 0
			g.Window = r.win.Key
		}
		g.Ref.Begin()
		g.Ref.Started = now.UTC().Format(time.RFC3339Nano)
		ref = g.Ref
		g.Count++
		g.Request = dates
		g.Reason = "正在同步"
		g.Next = 0
		w.Running = target
		w.Last = now.Unix()
		run = ScheduledRun{Kind: kind, Origin: origin, Range: dates, Target: target, Status: "running", Through: w.Through}
		return r.saveAttempt(tx, ref, run)
	})
	if err != nil {
		return err
	}
	if ref.ID == "" {
		r.pending(w, history)
		return nil
	}
	defer func() {
		if result != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			_ = pauseScheduledAttempts(ctx, r.s.db, ref)
		}
	}()
	xml, fetchErr := r.fetch(kind, scope, dates)
	if err = r.ctx.Err(); err != nil {
		return err
	}
	var batch scheduledBatch
	reason := ""
	if fetchErr != nil {
		reason = classifyFlex(fetchErr)
	} else {
		batch, err = scheduledReport(kind, scope, r.snap, dates, history, xml)
		if err != nil {
			reason = waitingReport
			if errors.Is(err, errFlexScope) {
				reason = changedScope
			}
		}
	}
	writeFailed := false
	err = r.transact(kind, &w, func(tx *sql.Tx, changes *TradeChanges) error {
		if reason == "" {
			p, e := readProof(r.ctx, tx, kind)
			if e != nil {
				return e
			}
			if !compatible(scope, p) {
				return errFlexScope
			}
			if e = batch.write(r.ctx, tx, changes); e != nil {
				writeFailed = true
				return e
			}
			if e = saveProof(r.ctx, tx, kind, scope.Scope, batch.proof); e != nil {
				return e
			}
			if e = w.reconcile(r.ctx, tx, kind, scope, r.snap); e != nil {
				return e
			}
			if _, e = tx.ExecContext(r.ctx, "UPDATE ibkr_flex_config SET verified=verified | ? WHERE id=1 AND revision=?", flexBit(kind), r.snap.revision); e != nil {
				return e
			}
		}
		return r.finish(tx, &w, run, ref, reason)
	})
	if errors.Is(err, errFlexScope) || (writeFailed && r.ctx.Err() == nil) {
		// The business transaction rolled back. Revalidate the grant before
		// recording this item's failure. A failed checkpoint still stops the run.
		reason = changedScope
		if !errors.Is(err, errFlexScope) {
			reason = "本批写入失败，将在下一窗口重试"
		}
		w, err = readWork(r.ctx, r.s.db, r.id, kind)
		if err == nil {
			err = r.transact(kind, &w, func(tx *sql.Tx, changes *TradeChanges) error { return r.finish(tx, &w, run, ref, reason) })
		}
	}
	r.pending(w, history)
	return err
}

func (r *scheduleRunner) pending(w scheduleWork, history bool) {
	if w.Paused != "" {
		return
	}
	for d, g := range w.Days {
		if g.Next > r.now().Unix() {
			r.earlier(time.Unix(g.Next, 0))
		} else if d < w.Target && history && (g.Window != r.win.Key || g.Count < 4) {
			r.earlier(r.now().Add(time.Minute))
		}
	}
}

func (r *scheduleRunner) finish(tx *sql.Tx, w *scheduleWork, run ScheduledRun, ref RunRef, reason string) error {
	w.Running = ""
	run.Status = "completed"
	run.Through = w.Through
	if reason != "" {
		run.Status = "failed"
		run.Error = reason
	}
	if reason == changedScope || reason == invalidQuery {
		if _, err := tx.ExecContext(r.ctx, "UPDATE ibkr_flex_config SET verified=verified & ? WHERE id=1 AND revision=?", 15&^flexBit(run.Kind), r.snap.revision); err != nil {
			return err
		}
	}
	if reason == changedScope || reason == invalidQuery || reason == invalidToken {
		w.Paused = reason
		run.Status = "paused"
		if reason != changedScope {
			w.FailedRevision = r.snap.revision
		}
	}
	var retryAt int64
	if leader := w.Days[run.Target]; leader != nil && leader.Count < 4 && (reason == waitingNet || reason == waitingRate) {
		delay := time.Duration(15<<(max(leader.Count, 1)-1)) * time.Second
		if reason == waitingRate {
			delay = time.Minute
		}
		retryAt = r.now().Add(delay).Unix()
	}
	for day, g := range w.Days {
		if day < run.Range.From || day > run.Range.To {
			continue
		}
		if reason == "" {
			run.Status = "partial"
			run.Error = waitingReport
		}
		g.Reason = run.Error
		g.Next = r.win.Next.Unix()
		if g.LastDay != r.win.Day {
			g.LastDay = r.win.Day
			g.Days++
		}
		if day < w.Target && g.Days >= 3 {
			g.Next = r.win.Weekly.Unix()
		}
		// A historical request is budgeted by its first missing day. Keep
		// its other days due together, without duplicating a latest-day retry.
		if retryAt != 0 && (day == run.Target || run.Origin == "compensation") && (day >= w.Target || g.Days < 3) {
			g.Next = min(g.Next, retryAt)
		}
	}
	if reason == invalidToken {
		if _, e := tx.ExecContext(r.ctx, "UPDATE ibkr_flex_config SET verified=0 WHERE id=1 AND revision=?", r.snap.revision); e != nil {
			return e
		}
		for kind := range r.plan.Reports {
			if kind == run.Kind {
				continue
			}
			other, e := readWork(r.ctx, tx, r.id, kind)
			if e != nil {
				return e
			}
			if other.Paused == "" {
				other.Paused = reason
				other.FailedRevision = r.snap.revision
			}
			if e = saveWork(r.ctx, tx, r.id, kind, other); e != nil {
				return e
			}
		}
	}
	return r.saveAttempt(tx, ref, run)
}
