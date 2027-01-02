package ingestion

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"time"

	"huikan/internal/calendar"
)

var ErrScheduleMissing = errors.New("请先在本空间验证报表范围")
var ErrScheduleRevision = errors.New("报表或授权已变化，请刷新后核对")
var ErrScheduleRevoked = errors.New("授权已失效")

type schedulePlan struct {
	Binding string
	Created time.Time
	Reports map[string]reportProof
}

type dueDay struct {
	Request                 calendar.Range
	Ref                     RunRef
	Window, LastDay, Reason string
	Count, Days             int
	Next                    int64
	Missing                 []AccountCurrency
}

type ScheduleActual struct {
	AccountCurrency
	Through *string `json:"through"`
}

type scheduleWork struct {
	Cutoff, ReviewFrom, Applicable          string
	Actual                                  []ScheduleActual
	Registered, Target, Through, Week, From string
	Paused, Running                         string
	FailedRevision                          int64
	Last                                    int64
	Days                                    map[string]*dueDay
}

type ScheduleIndex struct {
	ID, Revision, Space string
	Due                 int64
}

type ScheduleEdit struct {
	Enabled                bool
	Revision, FlexRevision string
}

type ScheduleStatus struct {
	Enabled      bool             `json:"enabled"`
	Revision     string           `json:"revision"`
	FlexRevision string           `json:"flexRevision"`
	Timezone     string           `json:"timezone"`
	Windows      []string         `json:"windows"`
	Reports      []ScheduleReport `json:"reports"`
	Complete     int              `json:"complete"`
	Total        int              `json:"total"`
	Last         *time.Time       `json:"lastAttemptAt"`
	Next         *time.Time       `json:"nextAttemptAt"`
	GapCount     int              `json:"gapCount"`
	Reason       string           `json:"reason,omitempty"`
}

type ScheduleReport struct {
	Review     *calendar.Range   `json:"review,omitempty"`
	Actual     []ScheduleActual  `json:"actual,omitempty"`
	Kind       string            `json:"kind"`
	Included   bool              `json:"included"`
	Configured bool              `json:"configured"`
	Verified   bool              `json:"verified"`
	Accounts   []AccountCurrency `json:"accounts,omitempty"`
	Authorized []AccountCurrency `json:"authorized,omitempty"`
	Target     string            `json:"target,omitempty"`
	Through    *string           `json:"through"`
	Status     string            `json:"status"`
	Reason     string            `json:"reason,omitempty"`
	Gaps       []ScheduleGap     `json:"gaps,omitempty"`
}

type ScheduleGap struct {
	Date     string            `json:"date"`
	Accounts []AccountCurrency `json:"accounts"`
	Reason   string            `json:"reason"`
	Next     *time.Time        `json:"nextAttemptAt"`
}

func stamp(sec int64) *time.Time {
	if sec <= 0 {
		return nil
	}
	t := time.Unix(sec, 0).UTC()
	return &t
}

func readPlan(ctx context.Context, db flexReader, id, binding string) (p schedulePlan, err error) {
	var raw string
	err = db.QueryRowContext(ctx, "SELECT payload FROM ibkr_sync_plans WHERE grant_id=? AND revoked=0", id).Scan(&raw)
	if err == sql.ErrNoRows {
		return p, ErrScheduleRevoked
	}
	if err != nil {
		return p, err
	}
	if err = json.Unmarshal([]byte(raw), &p); err == nil && (p.Binding != binding || len(p.Reports) == 0) {
		err = ErrScheduleRevoked
	}
	return
}

func readWork(ctx context.Context, db flexReader, id, kind string) (w scheduleWork, err error) {
	var raw string
	err = db.QueryRowContext(ctx, "SELECT payload FROM ibkr_sync_work WHERE grant_id=? AND kind=?", id, kind).Scan(&raw)
	if err == sql.ErrNoRows {
		w.Days = make(map[string]*dueDay)
		return w, nil
	}
	if err == nil {
		err = json.Unmarshal([]byte(raw), &w)
		if err == nil && w.Days == nil {
			err = errFlexStorage
		}
	}
	return
}

func saveWork(ctx context.Context, tx *sql.Tx, id, kind string, w scheduleWork) error {
	raw, err := json.Marshal(w)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ibkr_sync_work(grant_id,kind,payload) VALUES(?,?,?) AS incoming ON DUPLICATE KEY UPDATE payload=incoming.payload`, id, kind, string(raw))
	return err
}

func compatible(a, b reportProof) bool {
	return a.Generation != "" && a.Generation == b.Generation && a.Scope == b.Scope && slices.Equal(a.Subjects, b.Subjects)
}

func (s *Service) ScheduleSettings(ctx context.Context, index ScheduleIndex, edit *ScheduleEdit, now time.Time, activate func(string) error) (ScheduleStatus, error) {
	s.flex.mu.Lock()
	defer s.flex.mu.Unlock()
	st, candidate, err := s.scheduleStatus(ctx, index, now)
	if err != nil || edit == nil {
		return st, err
	}
	if edit.Revision != st.Revision {
		return st, ErrScheduleRevision
	}
	id := ""
	if edit.Enabled {
		if edit.FlexRevision != st.FlexRevision || s.flex.active > 0 || s.flex.scheduled > 0 {
			return st, ErrScheduleRevision
		}
		if len(candidate.Reports) == 0 {
			return st, ErrScheduleMissing
		}
		id = newID()
		previous := ""
		if st.Enabled {
			previous = index.ID
		}
		if err = s.stageSchedule(ctx, previous, id, candidate); err != nil {
			return st, err
		}
	}
	// An orphan candidate cannot run. Never replace a successful index on failure.
	if err = activate(id); err != nil {
		return st, err
	}
	return st, nil
}

// Retain dates as evidence of an unresolved gap after a fresh confirmation.
// No old run id, retry budget or request is executable under the new grant.
// Only the same verified scope may adopt a date, and process reconciles it
// against current business rows before authorizing any transfer.
func retainedDates(ctx context.Context, tx *sql.Tx, binding, kind string, proof reportProof) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT w.payload FROM ibkr_sync_work w JOIN ibkr_sync_plans p ON p.grant_id=w.grant_id
 WHERE w.kind=? AND p.revoked=0 AND json_extract(p.payload,'$.Binding')=?
 AND json_extract(p.payload,?)=?`, kind, binding, "$.Reports."+kind+".Generation", proof.Generation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dates []string
	for rows.Next() {
		var raw string
		var w scheduleWork
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err = json.Unmarshal([]byte(raw), &w); err != nil {
			return nil, err
		}
		for day := range w.Days {
			dates = append(dates, day)
		}
	}
	return dates, rows.Err()
}

// Preserve the original dates and request budgets for unchanged items when
// adding a report. Closed and restored grants are never used as a work queue.
func (s *Service) stageSchedule(ctx context.Context, previous, id string, candidate schedulePlan) error {
	raw, err := json.Marshal(candidate)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO ibkr_sync_plans(grant_id,payload) VALUES (?,?)", id, string(raw)); err != nil {
		return err
	}
	var old schedulePlan
	if previous != "" {
		old, err = readPlan(ctx, tx, previous, candidate.Binding)
		if err != nil {
			return err
		}
	}
	for kind, proof := range candidate.Reports {
		var w scheduleWork
		if compatible(proof, old.Reports[kind]) {
			w, err = readWork(ctx, tx, previous, kind)
			if err != nil {
				return err
			}
			if w.Registered == "" {
				w.register(kind, proof, old.Created, windowAt(candidate.Created))
			}
			w.Paused, w.Running, w.FailedRevision = "", "", 0
			for _, g := range w.Days {
				g.Ref = RunRef{}
			}
		} else {
			dates, err := retainedDates(ctx, tx, candidate.Binding, kind, proof)
			if err != nil {
				return err
			}
			if len(dates) == 0 {
				continue
			}
			w.Days = make(map[string]*dueDay)
			w.register(kind, proof, candidate.Created, windowAt(candidate.Created))
			for _, d := range dates {
				if d >= w.Applicable && d <= w.Target {
					w.Days[d] = &dueDay{}
				}
			}
		}
		if err = saveWork(ctx, tx, id, kind, w); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) scheduleStatus(ctx context.Context, index ScheduleIndex, now time.Time) (ScheduleStatus, schedulePlan, error) {
	st := ScheduleStatus{Timezone: "America/New_York", Windows: slices.Clone(scheduleWindows)}
	candidate := schedulePlan{Binding: s.flex.binding, Created: now.UTC(), Reports: map[string]reportProof{}}
	snap, err := s.readFlex(ctx)
	if err == errFlexStorage || err == errFlexDenied {
		return st, candidate, err
	}
	if err != nil {
		st.Reason = "连接不可用，请修复连接或关闭自动同步"
	}
	st.FlexRevision = strconv.FormatInt(snap.revision, 10)
	var plan schedulePlan
	if index.ID != "" {
		plan, err = readPlan(ctx, s.db, index.ID, s.flex.binding)
		if err != nil && !errors.Is(err, ErrScheduleRevoked) {
			return st, candidate, err
		}
		if err == nil {
			st.Enabled = true
			st.Next = stamp(index.Due)
		}
	}
	hash := sha256.New()
	json.NewEncoder(hash).Encode([]string{index.Space, index.Revision, index.ID, st.FlexRevision})
	var last int64
	for _, kind := range flexKinds {
		p, err := readProof(ctx, s.db, kind)
		if err != nil {
			return st, candidate, err
		}
		r := ScheduleReport{Kind: kind, Configured: flexConfigured(snap.credentials(kind)), Status: "unconfigured"}
		if r.Configured {
			r.Status = "unverified"
		}
		if snap.revision > 0 && snap.state == "connected" && snap.verified&flexBit(kind) != 0 && p.Scope != "" && p.Scope == snap.scopeKey(kind) && len(p.Subjects) > 0 {
			r.Verified = true
			r.Accounts = p.Subjects
			r.Status = "ready"
			candidate.Reports[kind] = p
			json.NewEncoder(hash).Encode([]string{kind, p.Generation})
		}
		if scope, ok := plan.Reports[kind]; ok && st.Enabled {
			r.Authorized = scope.Subjects
			r.Included = true
			st.Total++
			w, err := readWork(ctx, s.db, index.ID, kind)
			if err != nil {
				return st, candidate, err
			}
			last = max(last, w.Last)
			r.Target = w.Target
			r.Actual = w.Actual
			if w.ReviewFrom != "" && w.Applicable > w.ReviewFrom {
				r.Review = &calendar.Range{From: w.ReviewFrom, To: shiftDay(w.Applicable, -1)}
			}
			if w.Through != "" {
				r.Through = &w.Through
			}
			r.Status = "waiting"
			if w.Target != "" && w.Days[w.Target] == nil {
				r.Status = "done"
				st.Complete++
			}
			if w.Running != "" {
				r.Status = "running"
			}
			r.Reason = w.Paused
			if w.FailedRevision > 0 && w.FailedRevision != snap.revision {
				r.Reason = ""
			}
			if !compatible(scope, p) || snap.scopeKey(kind) != scope.Scope {
				r.Reason = "报表范围变化，请重新验证并确认"
			}
			if st.Reason != "" {
				r.Reason = st.Reason
			}
			if r.Reason != "" {
				r.Status = "paused"
			}
			for date, d := range w.Days {
				next := stamp(d.Next)
				if r.Status == "paused" {
					next = nil
				}
				if date == w.Target && r.Status == "waiting" {
					r.Reason = d.Reason
				}
				r.Gaps = append(r.Gaps, ScheduleGap{date, d.Missing, d.Reason, next})
				if date != w.Target {
					st.GapCount++
				}
			}
			slices.SortFunc(r.Gaps, func(a, b ScheduleGap) int {
				if a.Date > b.Date {
					return -1
				}
				if a.Date < b.Date {
					return 1
				}
				return 0
			})
		}
		st.Reports = append(st.Reports, r)
	}
	if st.Enabled && st.Total > 0 {
		runnable := false
		for _, r := range st.Reports {
			if r.Included && r.Status != "paused" {
				runnable = true
			}
		}
		if !runnable {
			st.Next = nil
		}
	}
	st.Last = stamp(last)
	st.Revision = hex.EncodeToString(hash.Sum(nil))
	return st, candidate, nil
}
