package ingestion

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"time"

	"huikan/internal/calendar"
)

type RunRef struct {
	ID      string `json:"runId,omitempty"`
	Attempt int    `json:"attempt,omitempty"`
	Started string `json:"startedAt,omitempty"`
}

func (ref *RunRef) Begin() {
	if ref.ID == "" {
		var id [16]byte
		_, _ = rand.Read(id[:])
		ref.ID = hex.EncodeToString(id[:])
	}
	ref.Attempt++
	ref.Started = time.Now().UTC().Format(time.RFC3339Nano)
}

type ibkrRunWriter interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}

func saveIBKRRun(ctx context.Context, db ibkrRunWriter, ref RunRef, kind string, payload []byte) error {
	if ref.ID == "" {
		return nil
	}
	_, err := db.ExecContext(ctx, `INSERT INTO ibkr_sync_attempts VALUES (?, ?, ?, ?, ?)
		AS incoming ON DUPLICATE KEY UPDATE payload=incoming.payload`,
		ref.ID, ref.Attempt, kind, ref.Started, string(payload))
	return err
}

type ibkrRunRecord struct {
	RunRef
	Kind   string          `json:"kind"`
	Result json.RawMessage `json:"result"`
}

var errIBKRRunNotFound = errors.New("找不到这轮增量同步")
var errIBKRRunBusy = errors.New("已有增量同步正在运行，请等待当前任务完成")
var ErrIBKRRunNoRetry = errors.New("该项目已完成、正在处理或待配置报表")

func (s *Service) readIBKRRefreshRun(ctx context.Context, id string) (*Refresh, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM ibkr_sync_attempts
		WHERE run_id=? AND kind='refresh' ORDER BY attempt DESC LIMIT 1`, id).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errIBKRRunNotFound
	}
	if err != nil {
		return nil, err
	}
	return decodeRefresh(payload)
}

type ibkrDirectRunKey struct{}

type ibkrDirectRun struct {
	scope   map[string]string
	Range   *calendar.Range `json:"range,omitempty"`
	Status  string          `json:"status"`
	Error   string          `json:"error,omitempty"`
	Through string          `json:"through,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
}

func (s *Service) recordIBKRDirectRun(ctx context.Context, ref RunRef, kind string, result *ibkrDirectRun) {
	payload, err := json.Marshal(struct {
		*ibkrDirectRun
		Keys map[string]string `json:"scopeKeys,omitempty"`
	}{result, result.scope})
	if err == nil {
		err = saveIBKRRun(ctx, s.db, ref, kind, payload)
	}
	if err != nil {
		log.Printf("record IBKR run: %v", err)
	}
}

// Interactive requests cannot resume across a process restart. Background jobs use their own checkpoints.
func (s *Service) CloseInterruptedIBKRDirectRuns() error {
	return closeInterruptedDirect(context.Background(), s.db)
}
func closeInterruptedDirect(ctx context.Context, db ibkrRunWriter) error {
	_, err := db.ExecContext(ctx, `UPDATE ibkr_sync_attempts
		SET payload=json_set(payload, '$.status', 'paused', '$.error', '服务重启前请求未结束，请先核对实际覆盖再补齐')
		WHERE kind NOT IN ('refresh','nav-history','trade-history','scheduled') AND json_extract(payload, '$.status')='running'`)
	return err
}

// Only close the log entry. The persistent request count and original gap
// belong to the plan and are reconciled independently at the next scan.
func pauseScheduledAttempts(ctx context.Context, db ibkrRunWriter, ref RunRef) error {
	_, err := db.ExecContext(ctx, `UPDATE ibkr_sync_attempts SET payload=json_set(payload, '$.status', 'paused', '$.error', '自动请求已中断，将按有效授权核对覆盖')
   WHERE kind='scheduled' AND json_extract(payload,'$.status')='running' AND (?='' OR (run_id=? AND attempt=?))`, ref.ID, ref.ID, ref.Attempt)
	return err
}

func (s *Service) lockIBKRReport(kind string) (func(), error) {
	if _, busy := s.ibkrReportRunning.LoadOrStore(kind, true); busy {
		return nil, errors.New("此数据项已有任务正在运行，请查看当前进度后再试")
	}
	return func() { s.ibkrReportRunning.Delete(kind) }, nil
}
