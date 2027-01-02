package ingestion

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"time"
)

var errFlexScope = errors.New("报表查询、账户或基础币种范围已变化或无法核实，请开始新任务")

func (v flexValues) scopeKey(kind string) string {
	cfg := v.credentials(kind)
	if !flexConfigured(cfg) {
		return ""
	}
	sum := sha256.Sum256([]byte("flex-v1\x00" + kind + "\x00" + cfg.QueryID + "\x00" + v.currency(kind)))
	return hex.EncodeToString(sum[:])
}

// Do not expose query fingerprints through progress or history responses.
// Old jobs can be displayed without inventing an identity for their queries.
type refreshCheckpoint struct {
	Refresh
	Keys map[string]string `json:"scopeKeys,omitempty"`
}

func decodeRefresh(payload string) (*Refresh, error) {
	var stored refreshCheckpoint
	if err := json.Unmarshal([]byte(payload), &stored); err != nil {
		return nil, err
	}
	job := &stored.Refresh
	for i := range job.Stages {
		stage := &job.Stages[i]
		stage.scope = stored.Keys[stage.Kind]
	}
	if job.ConfiguredKinds == nil {
		for _, stage := range job.Stages {
			switch stage.Status {
			case "done", "failed", "running", "paused":
				job.ConfiguredKinds = append(job.ConfiguredKinds, stage.Kind)
			case "skipped":
				if stage.Error != errIBKRRefreshConfig.Error() {
					job.UnknownScope = true
				}
			default:
				job.UnknownScope = true
			}
		}
	}
	return job, nil
}

func saveRefreshTx(ctx context.Context, tx *sql.Tx, job *Refresh) error {
	stored := refreshCheckpoint{Refresh: *job, Keys: make(map[string]string)}
	for _, stage := range job.Stages {
		if stage.scope != "" {
			stored.Keys[stage.Kind] = stage.scope
		}
	}
	payload, err := json.Marshal(stored)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO ibkr_refresh VALUES (1, ?)
  AS incoming ON DUPLICATE KEY UPDATE payload=incoming.payload`, string(payload)); err != nil {
		return err
	}
	return saveIBKRRun(ctx, tx, job.RunRef, "refresh", payload)
}

func readRefresh(ctx context.Context, db flexReader) (*Refresh, error) {
	var payload string
	err := db.QueryRowContext(ctx, "SELECT payload FROM ibkr_refresh WHERE id=1").Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return decodeRefresh(payload)
}

func (s *Service) ReadIBKRRefresh(ctx context.Context) (*Refresh, error) {
	return readRefresh(ctx, s.db)
}

func (s *Service) SaveIBKRRefresh(ctx context.Context, job *Refresh) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = saveRefreshTx(ctx, tx, job); err != nil {
		return err
	}
	return tx.Commit()
}

func (stage RefreshStage) clone() RefreshStage {
	stage.Receipts = slices.Clone(stage.Receipts)
	if stage.Result != nil {
		result := *stage.Result
		result.Pending = slices.Clone(result.Pending)
		result.Conflicts = slices.Clone(result.Conflicts)
		stage.Result = &result
	}
	return stage
}

// A crash must never leave committed rows without the account receipts needed
// to validate the next retry. Network and XML parsing finish before BeginTx.
func (s *Service) commitRefreshBatch(ctx context.Context, job *Refresh, stage *RefreshStage, proof reportProof, write func(*sql.Tx, *TradeChanges) error) (err error) {
	before := stage.clone()
	defer func() {
		if err != nil {
			*stage = before
			log.Printf("commit IBKR %s batch: %T", stage.Kind, err)
			err = errors.New("保存报表与同步进度失败，本批已回滚，请重试")
		}
	}()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changes, err := s.startReview(ctx, tx, stage.Kind)
	if err != nil {
		return err
	}
	if err = write(tx, changes); err != nil {
		return err
	}
	if err = saveProof(ctx, tx, stage.Kind, stage.scope, proof); err != nil {
		return err
	}
	if err = saveRefreshTx(ctx, tx, job); err != nil {
		return err
	}
	if err := finishReview(changes); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) CloseInterruptedMemberRuns() error {
	if s.flex.binding == "" || s.flex.binding == adminBinding {
		return errFlexDenied
	}
	ctx := context.Background()
	// This service is still private to the workspace factory. A missing key
	// must not block access to history or XML imports.
	snap, configErr := s.readFlex(ctx)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = pauseScheduledAttempts(ctx, tx, RunRef{}); err != nil {
		return err
	}
	if err = closeInterruptedDirect(ctx, tx); err != nil {
		return err
	}
	job, err := readRefresh(ctx, tx)
	if err != nil {
		return err
	}
	if job != nil && job.Status == "running" {
		for i := range job.Stages {
			stage := &job.Stages[i]
			if stage.Status == "pending" || stage.Status == "running" {
				switch {
				case stage.scope == "" || configErr == nil && stage.scope != snap.scopeKey(stage.Kind):
					stage.pause("scope", errFlexScope.Error())
				case configErr != nil:
					stage.pause("connection", configErr.Error())
				default:
					stage.pause("interrupted", "服务重启，核对进度后可手动重试")
				}
			}
		}
		job.finish()
		if err = saveRefreshTx(ctx, tx, job); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (stage *RefreshStage) pause(reason, message string) {
	stage.Status, stage.PauseReason, stage.Error = "paused", reason, message
}

func (job *Refresh) finish() {
	job.Status = "completed"
	for _, s := range job.Stages {
		switch s.Status {
		case "paused", "running", "pending":
			job.Status = "paused"
			return
		case "failed":
			job.Status = "partial"
		}
	}
	if job.UnknownScope || len(job.ConfiguredKinds) == 0 {
		job.Status = "paused"
	}
}

func sameAccounts(expected []ScopeReceipt, received map[AccountCurrency]string) bool {
	if len(expected) == 0 {
		return true
	}
	for _, receipt := range expected {
		if _, ok := received[receipt.AccountCurrency]; !ok {
			return false
		}
	}
	return len(expected) == len(received)
}

// Use dates from the same report configuration only. A previous account's
// ledger (or an unrelated manual upload) cannot shorten a new query's range.
func (s *Service) latestFlexDate(ctx context.Context, stage *RefreshStage) (string, bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT kind,payload FROM ibkr_sync_attempts WHERE (kind='refresh' OR kind='scheduled' OR kind=?)
  AND json_extract(payload,?)=? ORDER BY started_at DESC`, stage.Kind, "$.scopeKeys."+stage.Kind, stage.scope)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var latest string
	for rows.Next() {
		var kind, raw string
		if err = rows.Scan(&kind, &raw); err != nil {
			return "", false, err
		}
		if kind == "scheduled" {
			var run ScheduledRun
			if err = json.Unmarshal([]byte(raw), &run); err != nil {
				return "", false, err
			}
			if run.Status == "completed" || run.Status == "partial" {
				latest = max(latest, run.Through)
			}
		} else if kind == "refresh" {
			job, err := decodeRefresh(raw)
			if err != nil {
				return "", false, err
			}
			for _, prev := range job.Stages {
				if prev.Kind != stage.Kind {
					continue
				}
				if prev.PauseReason == "scope" {
					return latest, latest == "", nil
				}
				if prev.Through != "" {
					latest = max(latest, prev.Through)
				}
			}
		} else {
			var run ibkrDirectRun
			if err = json.Unmarshal([]byte(raw), &run); err != nil {
				return "", false, err
			}
			if run.Status == "completed" {
				latest = max(latest, run.Through)
			}
		}
	}
	return latest, false, rows.Err()
}

func (s *Service) planRefresh(snap flexSnapshot, target string) *Refresh {
	job := &Refresh{Status: "running", Target: target}
	for _, kind := range flexKinds {
		stage := RefreshStage{Kind: kind, RequestTo: target, Status: "pending", scope: snap.scopeKey(kind)}
		if kind == "positions" {
			stage.RequestTo = ibkrPositionTarget(target, latestCompletedSession())
		}
		if stage.scope == "" {
			if s.flex.binding != adminBinding {
				continue
			}
			stage.Status, stage.Error = "skipped", errIBKRRefreshConfig.Error()
		} else {
			job.ConfiguredKinds = append(job.ConfiguredKinds, kind)
		}
		job.Stages = append(job.Stages, stage)
	}
	job.Begin()
	return job
}

// Prepare an explicit target for a new run. Never call for an existing
// checkpoint: that would give a legacy job today's scope.
func (s *Service) PlanIBKRRefresh(ctx context.Context, target string) (*Refresh, error) {
	if _, err := time.Parse(time.DateOnly, target); err != nil {
		return nil, err
	}
	snap, release, err := s.beginFlex(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return s.planRefresh(snap, target), nil
}

func (s *Service) prepareRetry(job *Refresh, kind string, snap flexSnapshot) bool {
	job.RetryKinds = nil
	for i := range job.Stages {
		stage := &job.Stages[i]
		if kind != "" && kind != stage.Kind {
			continue
		}
		switch stage.Status {
		case "skipped":
			if kind == "" || s.flex.binding != adminBinding || stage.scope != "" || stage.Error != errIBKRRefreshConfig.Error() || stage.From != "" || len(stage.Receipts) > 0 || snap.scopeKey(stage.Kind) == "" {
				continue
			}
			stage.scope = snap.scopeKey(stage.Kind)
			if !slices.Contains(job.ConfiguredKinds, stage.Kind) {
				job.ConfiguredKinds = append(job.ConfiguredKinds, stage.Kind)
			}
		case "paused":
			if stage.PauseReason == "scope" {
				continue
			}
		case "failed":
		default:
			continue
		}
		stage.Status, stage.Error, stage.PauseReason = "pending", "", ""
		job.RetryKinds = append(job.RetryKinds, stage.Kind)
	}
	if len(job.RetryKinds) == 0 {
		return false
	}
	job.Status = "running"
	job.Begin()
	return true
}
