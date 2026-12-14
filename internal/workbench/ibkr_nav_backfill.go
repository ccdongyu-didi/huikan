package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"
)

const ibkrNAVBackfillSchema = `CREATE TABLE IF NOT EXISTS ibkr_nav_backfill (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload TEXT NOT NULL,
	config_key TEXT NOT NULL
)`

type navBackfillBatch struct {
	Range     reviewRange `json:"range"`
	Status    string      `json:"status"`
	Snapshots int         `json:"snapshots"`
	First     string      `json:"first,omitempty"`
	Last      string      `json:"last,omitempty"`
	Error     string      `json:"error,omitempty"`
}

type navBackfill struct {
	Status  string             `json:"status"`
	Batches []navBackfillBatch `json:"batches"`
	key     string
}

func newNAVBackfill(now time.Time) *navBackfill {
	job := &navBackfill{Status: "running"}
	for _, period := range historicalFlexRanges(now) {
		job.Batches = append(job.Batches, navBackfillBatch{Range: period, Status: "pending"})
	}
	return job
}

func (s *service) readNAVBackfill(ctx context.Context) (*navBackfill, error) {
	var payload string
	job := &navBackfill{}
	err := s.db.QueryRowContext(ctx, `SELECT payload, config_key FROM ibkr_nav_backfill WHERE id = 1`).Scan(&payload, &job.key)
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
func (s *service) saveNAVBackfill(ctx context.Context, job *navBackfill, points []ibkrNAVPoint) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := writeIBKRNAV(ctx, tx, points); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_nav_backfill (id, payload, config_key) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET payload = excluded.payload, config_key = excluded.config_key`, string(payload), job.key); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *service) handleNAVBackfill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		job, err := s.readNAVBackfill(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取 NAV 回填进度")
			return
		}
		writeJSON(w, http.StatusOK, job)
	case http.MethodPost:
		if r.Header.Get("X-IBKR-Import") != "1" {
			writeError(w, http.StatusBadRequest, "请通过成交导入页面发起同步")
			return
		}
		job, err := s.startNAVBackfill(r.Context(), false)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, job)
	default:
		methodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *service) resumeNAVBackfill() {
	if _, err := s.startNAVBackfill(context.Background(), true); err != nil {
		log.Printf("resume NAV backfill: %v", err)
	}
}

func (s *service) startNAVBackfill(ctx context.Context, resumeOnly bool) (*navBackfill, error) {
	s.navBackfillMu.Lock()
	defer s.navBackfillMu.Unlock()
	job, err := s.readNAVBackfill(ctx)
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
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) || (resumeOnly && job.key != key) {
		if resumeOnly {
			job.Status = "paused"
			return job, s.saveNAVBackfill(ctx, job, nil)
		}
		return nil, errors.New("请在本机配置有效的 IBKR NAV Query ID 和 Flex Token")
	}
	if job == nil || job.Status == "completed" || job.key != key {
		job = newNAVBackfill(time.Now())
		job.key = key
	}
	job.Status = "running"
	if !resumeOnly {
		for i := range job.Batches {
			if job.Batches[i].Status == "failed" {
				job.Batches[i].Status, job.Batches[i].Error = "pending", ""
			}
		}
	}
	if err := s.saveNAVBackfill(ctx, job, nil); err != nil {
		return nil, errors.New("无法保存 NAV 回填任务")
	}
	result := *job
	result.Batches = append([]navBackfillBatch(nil), job.Batches...)
	s.navBackfillRunning = true
	go s.runNAVBackfill(job, config, currency, downloadFlexReport)
	return &result, nil
}

func (s *service) runNAVBackfill(job *navBackfill, config flexCredentials, currency string, fetch flexReportFetcher) {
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
		var points []ibkrNAVPoint
		if err == nil {
			points, _, err = parseIBKRNAV(report, batch.Range, currency)
		}
		if err != nil {
			batch.Status, batch.Error = "failed", err.Error()
			if errors.Is(err, errFlexUnavailable) {
				batch.Error = errFlexUnavailable.Error()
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
			if saved, readErr := s.readNAVBackfill(ctx); readErr == nil && saved != nil {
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
	s.recordIBKRActivity(ctx, "nav-history", job.Status, "")
}
