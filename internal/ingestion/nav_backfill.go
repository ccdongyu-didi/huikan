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
	Error     string         `json:"error,omitempty"`
}

type NAVBackfill struct {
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

func (s *Service) startNAVBackfill(ctx context.Context, resumeOnly bool) (*NAVBackfill, error) {
	s.navBackfillMu.Lock()
	defer s.navBackfillMu.Unlock()
	job, err := s.ReadNAVBackfill(ctx)
	if err != nil {
		return nil, errors.New("无法读取 NAV 回填进度")
	}
	if s.navRefreshRunning {
		return nil, errors.New("正在更新增量净值，请完成后再回填")
	}
	if s.navBackfillRunning || (resumeOnly && (job == nil || job.Status != "running")) {
		return job, nil
	}
	config, currency := loadNAVConfig()
	key := fmt.Sprintf("%x", sha256.Sum256([]byte(config.QueryID+"\x00"+currency)))
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) || (resumeOnly && job.ConfigKey != key) {
		if resumeOnly {
			job.Status = "paused"
			return job, s.saveNAVBackfill(ctx, job, nil)
		}
		return nil, errors.New("请在本机配置有效的 IBKR NAV Query ID 和 Flex Token")
	}
	if job == nil || job.Status == "completed" || job.ConfigKey != key {
		job = NewNAVBackfill(time.Now())
		job.ConfigKey = key
	}
	job.Status = "running"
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
	s.navBackfillRunning = true
	go s.RunNAVBackfill(job, config, currency, downloadFlexReport)
	return &result, nil
}

func (s *Service) RunNAVBackfill(job *NAVBackfill, config FlexCredentials, currency string, fetch FlexReportFetcher) {
	defer func() {
		s.navBackfillMu.Lock()
		s.navBackfillRunning = false
		s.navBackfillMu.Unlock()
	}()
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
}
