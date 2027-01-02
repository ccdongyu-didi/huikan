package ingestion

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
)

type NAVBackfillBatch struct {
	Range     calendar.Range `json:"range"`
	Status    string         `json:"status"`
	Snapshots int            `json:"snapshots"`
	First     string         `json:"first,omitempty"`
	Last      string         `json:"last,omitempty"`
	Through   string         `json:"through,omitempty"`
	Error     string         `json:"error,omitempty"`
}

type NAVBackfill struct {
	PauseReason string            `json:"pauseReason,omitempty"`
	Error       string            `json:"error,omitempty"`
	Accounts    []AccountCurrency `json:"accounts,omitempty"`
	RunRef
	Status    string             `json:"status"`
	Batches   []NAVBackfillBatch `json:"batches"`
	ConfigKey string             `json:"-"`
}

func NewNAVBackfill(now time.Time) *NAVBackfill {
	job := &NAVBackfill{Status: "running"}
	for _, period := range historicalFlexRanges(now) {
		job.Batches = append(job.Batches, NAVBackfillBatch{Range: period, Status: "pending"})
	}
	return job
}

func (s *Service) ReadNAVBackfill(ctx context.Context) (*NAVBackfill, error) {
	var payload string
	job := &NAVBackfill{}
	err := s.db.QueryRowContext(ctx, `SELECT payload, config_key FROM ibkr_nav_backfill WHERE id = 1`).Scan(&payload, &job.ConfigKey)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(payload), job); err != nil {
		return nil, err
	}
	return job, nil
}

// A batch's snapshots and its checkpoint commit together.
func (s *Service) saveNAVBackfill(ctx context.Context, job *NAVBackfill, points []NAVPoint) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := accounts.WriteNAV(ctx, tx, points); err != nil {
		return err
	}
	if len(points) > 0 {
		if cfg, e := s.readBackfillScope(ctx, tx, "nav", job.ConfigKey); e != nil {
			return e
		} else if cfg != "" {
			if e = saveProof(ctx, tx, "nav", cfg, navProof(points)); e != nil {
				return e
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_nav_backfill (id, payload, config_key) VALUES (1, ?, ?)
		AS incoming ON DUPLICATE KEY UPDATE payload = incoming.payload, config_key = incoming.config_key`, string(payload), job.ConfigKey); err != nil {
		return err
	}
	if err := saveIBKRRun(ctx, tx, job.RunRef, "nav-history", payload); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) resumeNAVBackfill() {
	if _, err := s.startNAVBackfill(context.Background(), true); err != nil {
		log.Printf("resume NAV backfill: %v", err)
	}
}

func flexNAVKey(config FlexCredentials, currency string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(config.QueryID+"\x00"+currency)))
}

// Last is the newest row observed in any account. Only Through proves the
// common date for all accounts in a validated batch.
func (s *Service) backfillNAVThrough(ctx context.Context, snap flexSnapshot) (string, error) {
	job, err := s.ReadNAVBackfill(ctx)
	if err != nil || job == nil || job.PauseReason == "scope" || job.ConfigKey != flexNAVKey(snap.credentials("nav"), snap.Currency) {
		return "", err
	}
	var through string
	for _, batch := range job.Batches {
		if batch.Status == "done" {
			through = max(through, batch.Through)
		}
	}
	return through, nil
}

func (s *Service) startNAVBackfill(ctx context.Context, resumeOnly bool) (*NAVBackfill, error) {
	if s.flex.binding != adminBinding {
		return nil, errFlexDenied
	}
	s.navBackfillMu.Lock()
	defer s.navBackfillMu.Unlock()
	job, err := s.ReadNAVBackfill(ctx)
	if err != nil {
		return nil, errors.New("无法读取 NAV 回填进度")
	}
	if s.navBackfillRunning || (resumeOnly && (job == nil || job.Status != "running")) {
		return job, nil
	}
	unlock, err := s.lockIBKRReport("nav")
	if err != nil {
		return nil, err
	}
	snap, release, configErr := s.beginFlex(ctx)
	started := false
	defer func() {
		if !started {
			unlock()
			if release != nil {
				release()
			}
		}
	}()
	config := snap.credentials("nav")
	currency := snap.Currency
	key := flexNAVKey(config, currency)
	if configErr != nil || !flexConfigured(config) {
		if configErr == nil {
			configErr = errFlexUnconfigured
		}
		if resumeOnly {
			job.Status, job.PauseReason, job.Error = "paused", "connection", configErr.Error()
			return job, s.saveNAVBackfill(ctx, job, nil)
		}
		return nil, configErr
	}
	restart := job != nil && job.Status == "paused" && job.PauseReason == "scope"
	if job != nil && job.Status != "completed" && job.ConfigKey != key && !restart {
		job.Status, job.PauseReason, job.Error = "paused", "scope", errFlexScope.Error()
		return job, s.saveNAVBackfill(ctx, job, nil)
	}
	if job == nil || job.Status == "completed" || restart {
		job = NewNAVBackfill(time.Now())
		job.ConfigKey = key
	}
	job.Status, job.PauseReason, job.Error = "running", "", ""
	if !resumeOnly {
		for i := range job.Batches {
			if job.Batches[i].Status == "failed" {
				job.Batches[i].Status, job.Batches[i].Error = "pending", ""
			}
		}
	}
	if !resumeOnly || job.ID == "" {
		job.Begin()
	}
	if err := s.saveNAVBackfill(ctx, job, nil); err != nil {
		return nil, errors.New("无法保存 NAV 回填任务")
	}
	result := *job
	result.Batches = append([]NAVBackfillBatch(nil), job.Batches...)
	result.Accounts = append([]AccountCurrency(nil), job.Accounts...)
	s.navBackfillRunning = true
	started = true
	go func() {
		defer func() {
			s.navBackfillMu.Lock()
			defer s.navBackfillMu.Unlock()
			unlock()
			release()
			s.navBackfillRunning = false
		}()
		if s.RunNAVBackfill(job, config, currency, nil) {
			s.markVerified(context.Background(), snap, "nav")
		}
	}()
	return &result, nil
}

// RunNAVBackfill reports whether this attempt committed a new valid batch.
func (s *Service) RunNAVBackfill(job *NAVBackfill, config FlexCredentials, currency string, fetch FlexReportFetcher) (committed bool) {
	fetch = s.fetcher(fetch, false)
	ctx := context.Background()
	for i := range job.Batches {
		batch := &job.Batches[i]
		if batch.Status != "pending" {
			continue
		}
		report, err := fetchFlexHistoryBatch(ctx, config, batch.Range, fetch)
		var points []NAVPoint
		if err == nil {
			points, _, err = ParseIBKRNAV(report, batch.Range, currency)
		}
		if err == nil {
			received := map[AccountCurrency]string{}
			for _, point := range points {
				key := AccountCurrency{Account: point.Account, Currency: point.Currency}
				received[key] = max(received[key], point.Date)
			}
			if len(job.Accounts) == 0 {
				for key := range received {
					job.Accounts = append(job.Accounts, key)
				}
			} else {
				changed := len(job.Accounts) != len(received)
				for _, key := range job.Accounts {
					if _, ok := received[key]; !ok {
						changed = true
					}
				}
				if changed {
					job.Status, job.PauseReason, job.Error = "paused", "scope", errFlexScope.Error()
					if e := s.saveNAVBackfill(ctx, job, nil); e != nil {
						log.Printf("pause NAV backfill: %v", e)
					}
					return
				}
			}
			batch.Through = batch.Range.To
			for _, day := range received {
				batch.Through = min(batch.Through, day)
			}
		}
		if err != nil {
			batch.Status, batch.Error = "failed", err.Error()
			if errors.Is(err, ErrFlexUnavailable) {
				batch.Error = ErrFlexUnavailable.Error()
			}
		} else {
			batch.Status, batch.Snapshots = "done", len(points)
			batch.First, batch.Last = points[0].Date, points[0].Date
			for _, point := range points[1:] {
				batch.First = min(batch.First, point.Date)
				batch.Last = max(batch.Last, point.Date)
			}
		}
		if err := s.saveNAVBackfill(ctx, job, points); err != nil {
			log.Printf("save NAV backfill batch: %v", err)
			// Preserve the last committed checkpoint for a subsequent retry.
			if saved, readErr := s.ReadNAVBackfill(ctx); readErr == nil && saved != nil {
				saved.Status = "paused"
				if pauseErr := s.saveNAVBackfill(ctx, saved, nil); pauseErr != nil {
					log.Printf("pause NAV backfill: %v", pauseErr)
				}
			}
			return
		}
		committed = committed || batch.Status == "done"
	}
	job.Status = "completed"
	for _, batch := range job.Batches {
		if batch.Status == "failed" {
			job.Status = "partial"
			break
		}
	}
	if err := s.saveNAVBackfill(ctx, job, nil); err != nil {
		log.Printf("finish NAV backfill: %v", err)
		return
	}
	s.RecordIBKRActivity(ctx, "nav-history", job.Status, "")
	return committed
}
