package ingestion

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"huikan/internal/calendar"
)

type TradeBackfillBatch struct {
	Range      calendar.Range `json:"range"`
	Status     string         `json:"status"`
	Executions int            `json:"executions"`
	Skipped    int            `json:"skipped"`
	Accounts   []string       `json:"accounts,omitempty"`
	Error      string         `json:"error,omitempty"`
}

type TradeBackfill struct {
	PauseReason string `json:"pauseReason,omitempty"`
	RunRef
	Status      string               `json:"status"`
	Batches     []TradeBackfillBatch `json:"batches"`
	Incremental []TradeBackfillBatch `json:"incremental,omitempty"`
	Result      *ImportResult        `json:"result,omitempty"`
	First       string               `json:"first,omitempty"`
	Last        string               `json:"last,omitempty"`
	Error       string               `json:"error,omitempty"`
	ConfigKey   string               `json:"-"`
}

func ParseTradeBackfillBatch(data []byte, dates calendar.Range) ([]Fill, []string, int, error) {
	var report ibkrReport
	if err := xml.Unmarshal(data, &report); err != nil || len(report.Statements) == 0 {
		return nil, nil, 0, errors.New("无法读取 Activity Flex 成交报表")
	}
	accounts := make([]string, 0, len(report.Statements))
	for _, statement := range report.Statements {
		from, fromErr := flexDate(statement.From)
		to, toErr := flexDate(statement.To)
		if fromErr != nil || toErr != nil || from > dates.From || to < dates.To {
			return nil, nil, 0, errors.New("IBKR 报表未覆盖完整请求区间")
		}
		if statement.Account == "" || statement.Trades == nil {
			return nil, nil, 0, errors.New("报表缺少账户编号或 Trades 成交区块")
		}
		for _, row := range statement.Trades.Rows {
			if row.Level == "" || row.Category == "" || row.Currency == "" || row.Account != "" && row.Account != statement.Account {
				return nil, nil, 0, errors.New("成交缺少明细层级、资产类别、币种或账户不一致，请核对 Trades 字段")
			}
			if row.Category == "OPT" && row.Currency == "USD" && row.Level != "EXECUTION" {
				return nil, nil, 0, errors.New("请在 Trades 中选择 Executions 成交明细")
			}
		}
		if !slices.Contains(accounts, statement.Account) {
			accounts = append(accounts, statement.Account)
		}
	}
	seen := make(map[[2]string]Execution)
	fills, skipped, err := parseIBKRExecutions(report, seen)
	if err != nil {
		// The manual importer can point to a line in a file supplied by the user.
		// Online diagnostics must not reflect arbitrary values sent by a broker.
		return nil, nil, 0, errors.New("成交明细字段缺失、冲突或不支持，请核对 Trades 的 Executions 设置")
	}
	for i := range fills {
		fill := &fills[i]
		fill.Source = seen[[2]string{fill.Source.Account, fill.ID}]
		if fill.Item.Date < dates.From || fill.Item.Date > dates.To || !slices.Contains(accounts, fill.Source.Account) {
			return nil, nil, 0, errors.New("报表含请求区间外的成交或账户范围不一致")
		}
	}
	return fills, accounts, skipped, nil
}

func (s *Service) ReadTradeBackfill(ctx context.Context) (*TradeBackfill, error) {
	return readBackfill(ctx, s.db)
}

func readBackfill(ctx context.Context, reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) (*TradeBackfill, error) {
	var payload string
	job := &TradeBackfill{}
	err := reader.QueryRowContext(ctx, `SELECT config_key, payload FROM ibkr_trade_backfill WHERE id=1`).Scan(&job.ConfigKey, &payload)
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

func storeTradeBackfill(ctx context.Context, tx *sql.Tx, job *TradeBackfill) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ibkr_trade_backfill VALUES (1, ?, ?)
		AS incoming ON DUPLICATE KEY UPDATE config_key=incoming.config_key, payload=incoming.payload`, job.ConfigKey, string(payload))
	if err != nil || job.ID == "" {
		return err
	}
	record := *job
	record.Incremental = nil
	payload, err = json.Marshal(record)
	if err != nil {
		return err
	}
	return saveIBKRRun(ctx, tx, job.RunRef, "trade-history", payload)
}

func (s *Service) SaveTradeBackfillBatch(ctx context.Context, job *TradeBackfill, batch *TradeBackfillBatch, fills []Fill) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changes, err := s.startReview(ctx, tx, "trades")
	if err != nil {
		return err
	}
	if batch != nil && batch.Status == "done" {
		if len(batch.Accounts) > 0 {
			if cfg, e := s.readBackfillScope(ctx, tx, "trades", job.ConfigKey); e != nil {
				return e
			} else if cfg != "" {
				if e = saveProof(ctx, tx, "trades", cfg, tradeProof(batch.Accounts, batch.Range)); e != nil {
					return e
				}
			}
		}
		if err := writeTradeArchive(ctx, tx, job.ConfigKey, batch.Range, batch.Accounts, fills, changes); err != nil {
			return err
		}
	}
	if err := storeTradeBackfill(ctx, tx, job); err != nil {
		return err
	}
	// Only final evidence is allowed to change memberships. A checkpoint
	// with an incomplete archive must not dissolve or resume any group.
	if job.Status == "completed" || job.Status == "partial" {
		changes.CheckSaved = true
		if err := finishReview(changes); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func writeTradeArchive(ctx context.Context, tx *sql.Tx, key string, dates calendar.Range, accounts []string, fills []Fill, changes *TradeChanges) error {
	for _, account := range accounts {
		if err := recordReplacedExecutions(ctx, tx, changes, key, account, dates.From, dates.To); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ibkr_trade_execution_refs WHERE config_key=? AND account=? AND trade_id IN
 (SELECT trade_id FROM ibkr_trade_executions WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?)`, key, account, key, account, dates.From, dates.To); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM ibkr_trade_executions
 WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?`, key, account, dates.From, dates.To); err != nil {
			return err
		}
	}
	for _, fill := range fills {
		payload, err := json.Marshal(fill.Source)
		if err != nil {
			return err
		}
		// A repeated execution in a different batch is an inconsistent report, not a new fill.
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_trade_executions VALUES (?, ?, ?, ?, ?)`,
			key, fill.Source.Account, fill.ID, fill.Item.Date, string(payload)); err != nil {
			return err
		}
		changes.Archive["close:"+CloseKey(fill.Source.Account, fill.ID)] = true
		if err := indexExecution(ctx, tx, archiveKey{key, fill.Source.Account, fill.ID}); err != nil {
			return err
		}
	}
	return nil
}

func publicTradeBackfill(job *TradeBackfill) *TradeBackfill {
	if job == nil {
		return nil
	}
	result := *job
	result.Incremental = nil
	result.Batches = append([]TradeBackfillBatch(nil), job.Batches...)
	for i := range result.Batches {
		result.Batches[i].Accounts = nil
	}
	return &result
}

func (s *Service) resumeTradeBackfill() {
	if _, err := s.startTradeBackfill(context.Background(), true); err != nil {
		log.Printf("resume trade backfill: %v", err)
	}
}

func (s *Service) startTradeBackfill(ctx context.Context, resumeOnly bool) (*TradeBackfill, error) {
	if s.flex.binding != adminBinding {
		return nil, errFlexDenied
	}
	s.tradeBackfillMu.Lock()
	defer s.tradeBackfillMu.Unlock()
	job, err := s.ReadTradeBackfill(ctx)
	if err != nil {
		return nil, errors.New("无法读取历史成交同步进度")
	}
	if s.tradeBackfillRunning || (resumeOnly && (job == nil || job.Status != "running")) {
		return job, nil
	}
	unlock, err := s.lockIBKRReport("trades")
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
	config := snap.credentials("trades")

	key := flexTradeKey(config)
	if configErr != nil || !flexConfigured(config) {
		if configErr == nil {
			configErr = errFlexUnconfigured
		}
		if resumeOnly {
			job.Status, job.PauseReason, job.Error = "paused", "connection", configErr.Error()
			return job, s.SaveTradeBackfillBatch(ctx, job, nil, nil)
		}
		return nil, configErr
	}
	restart := job != nil && job.Status == "paused" && job.PauseReason == "scope"
	if job != nil && job.Status != "completed" && job.ConfigKey != key && !restart {
		job.Status, job.PauseReason, job.Error = "paused", "scope", errFlexScope.Error()
		return job, s.SaveTradeBackfillBatch(ctx, job, nil, nil)
	}
	if job == nil || job.Status == "completed" || restart {
		var incremental []TradeBackfillBatch
		if job != nil && !restart && job.ConfigKey == key {
			incremental = job.Incremental
		}
		job = &TradeBackfill{ConfigKey: key, Incremental: incremental}
		for _, dates := range historicalFlexRanges(time.Now()) {
			job.Batches = append(job.Batches, TradeBackfillBatch{Range: dates, Status: "pending"})
		}
	} else if !resumeOnly {
		for i := range job.Batches {
			if job.Batches[i].Status == "failed" {
				job.Batches[i].Status, job.Batches[i].Error = "pending", ""
			}
		}
	}
	job.Status, job.PauseReason, job.Error = "running", "", ""
	if !resumeOnly || job.ID == "" {
		job.Begin()
	}
	if err := s.SaveTradeBackfillBatch(ctx, job, nil, nil); err != nil {
		return nil, errors.New("无法保存历史成交同步任务")
	}
	reply := publicTradeBackfill(job)
	s.tradeBackfillRunning = true
	started = true
	go func() {
		defer func() {
			s.tradeBackfillMu.Lock()
			defer s.tradeBackfillMu.Unlock()
			unlock()
			release()
			s.tradeBackfillRunning = false
		}()
		if s.RunTradeBackfill(job, config, nil) {
			s.markVerified(context.Background(), snap, "trades")
		}
	}()
	return reply, nil
}

// RunTradeBackfill reports whether this attempt committed a new valid batch.
func (s *Service) RunTradeBackfill(job *TradeBackfill, config FlexCredentials, fetch FlexReportFetcher) (committed bool) {
	fetch = s.fetcher(fetch, false)
	ctx := context.Background()
	for i := range job.Batches {
		batch := &job.Batches[i]
		if batch.Status != "pending" {
			continue
		}
		data, err := fetchFlexHistoryBatch(ctx, config, batch.Range, fetch)
		var fills []Fill
		if err == nil {
			fills, batch.Accounts, batch.Skipped, err = ParseTradeBackfillBatch(data, batch.Range)
		}
		if err == nil {
			for _, prev := range job.Batches {
				if prev.Status != "done" || len(prev.Accounts) == 0 {
					continue
				}
				different := len(prev.Accounts) != len(batch.Accounts)
				for _, account := range prev.Accounts {
					if !slices.Contains(batch.Accounts, account) {
						different = true
					}
				}
				if different {
					job.Status, job.PauseReason, job.Error = "paused", "scope", errFlexScope.Error()
					batch.Accounts = nil
					if e := s.SaveTradeBackfillBatch(ctx, job, nil, nil); e != nil {
						log.Printf("pause trade backfill: %v", e)
					}
					return
				}
				break
			}
		}
		if err != nil {
			batch.Status, batch.Error = "failed", err.Error()
			if errors.Is(err, ErrFlexUnavailable) {
				batch.Error = ErrFlexUnavailable.Error()
			}
		} else {
			batch.Status, batch.Executions = "done", len(fills)
		}
		if err := s.SaveTradeBackfillBatch(ctx, job, batch, fills); err != nil {
			s.pauseTradeBackfill(ctx, err)
			return
		}
		committed = committed || batch.Status == "done"
	}
	if err := s.ApplyTradeBackfill(ctx, job); err != nil {
		s.pauseTradeBackfill(ctx, err)
		return
	}
	if job.Status == "partial" {
		s.RecordIBKRActivity(ctx, "trade-history", job.Status, "")
	}
	return committed
}

func (s *Service) pauseTradeBackfill(ctx context.Context, cause error) {
	log.Printf("trade backfill: %v", cause)
	saved, err := s.ReadTradeBackfill(ctx)
	if err == nil && saved != nil {
		saved.Status, saved.Error = "paused", "保存或配对未完成，可继续任务"
		if err := s.SaveTradeBackfillBatch(ctx, saved, nil, nil); err != nil {
			log.Printf("pause trade backfill: %v", err)
		}
	}
}

type tradeCoverage struct {
	Dates    calendar.Range
	afterGap bool
}

func flexTradeKey(config FlexCredentials) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(config.QueryID)))
}

func tradeBackfillCoverage(batches []TradeBackfillBatch) map[string][]tradeCoverage {
	byAccount := make(map[string][]calendar.Range)
	for _, batch := range batches {
		if batch.Status == "done" {
			for _, account := range batch.Accounts {
				byAccount[account] = append(byAccount[account], batch.Range)
			}
		}
	}
	coverage := make(map[string][]tradeCoverage)
	for account, ranges := range byAccount {
		slices.SortFunc(ranges, func(a, b calendar.Range) int {
			return strings.Compare(a.From, b.From)
		})
		var windows []tradeCoverage
		for _, dates := range ranges {
			if len(windows) > 0 {
				last := &windows[len(windows)-1]
				end, _ := time.Parse(time.DateOnly, last.Dates.To)
				if dates.From <= end.AddDate(0, 0, 1).Format(time.DateOnly) {
					last.Dates.To = max(last.Dates.To, dates.To)
					continue
				}
			}
			windows = append(windows, tradeCoverage{Dates: dates, afterGap: len(windows) > 0})
		}
		coverage[account] = windows
	}
	return coverage
}

func tradeArchiveCoverage(job *TradeBackfill) map[string][]tradeCoverage {
	return tradeBackfillCoverage(append(slices.Clone(job.Batches), job.Incremental...))
}

func sameTradeAccounts(coverage map[string][]tradeCoverage, subjects []AccountCurrency) bool {
	if len(coverage) != len(subjects) {
		return false
	}
	for _, subject := range subjects {
		if _, ok := coverage[subject.Account]; !ok {
			return false
		}
	}
	return true
}

// Manual online imports validate a new scope. Scheduled callers must already
// have checked the entire statement against the active grant before writing.
func applyOnlineTrades(ctx context.Context, tx *sql.Tx, snap flexSnapshot, dates calendar.Range, ids []string, fills []Fill, result *ImportResult, changes *TradeChanges) error {
	archive, err := readBackfill(ctx, tx)
	if err != nil {
		return err
	}
	key := flexTradeKey(snap.credentials("trades"))
	if archive != nil && archive.Status == "running" {
		return errors.New("成交回填尚未结束")
	}
	// IBKR can change the returned account set without changing the query ID.
	// Start independent coverage, retaining historical executions and ledger rows.
	if archive == nil || archive.ConfigKey != key || !sameTradeAccounts(tradeArchiveCoverage(archive), tradeProof(ids, dates).Subjects) {
		changes.CheckSaved = true
		archive = &TradeBackfill{ConfigKey: key, Status: "completed"}
	}
	archive.Incremental = appendIncrementalTradeCoverage(archive.Incremental, TradeBackfillBatch{Range: dates, Status: "done", Accounts: ids})
	return applyIncrementalTrades(ctx, tx, archive, dates, ids, fills, result, changes)
}

func (s *Service) ApplyTradeBackfill(ctx context.Context, job *TradeBackfill) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	changes, err := s.startReview(ctx, tx, "trades")
	if err != nil {
		return err
	}
	changes.CheckSaved = true
	result := ImportResult{}
	var items []ibkrClosedTrade
	rangeSaved := calendar.Range{}
	job.Status = "completed"
	job.First, job.Last = "", ""
	for _, batch := range job.Batches {
		if batch.Status == "failed" {
			job.Status = "partial"
		}
		if batch.Status != "done" {
			continue
		}
		if rangeSaved.From == "" || batch.Range.From < rangeSaved.From {
			rangeSaved.From = batch.Range.From
		}
		rangeSaved.To = max(rangeSaved.To, batch.Range.To)
		result.Skipped += batch.Skipped
	}
	for account, windows := range tradeArchiveCoverage(job) {
		for _, window := range windows {
			fills, err := readArchivedExecutions(ctx, tx, job.ConfigKey, account, window)
			if err != nil {
				return err
			}
			for _, fill := range fills {
				if job.First == "" || fill.Item.Date < job.First {
					job.First = fill.Item.Date
				}
				job.Last = max(job.Last, fill.Item.Date)
			}
			if window.afterGap {
				// Existing inventory at a mid-history gap is unknown; use broker P/L or leave the close pending.
				fills = slices.DeleteFunc(fills, func(fill Fill) bool { return fill.Source.Position == "O" })
			}
			closed, open, pending, err := matchIBKR(fills)
			if err != nil {
				return err
			}
			items = append(items, closed...)
			result.OpenContracts += open
			result.Pending = append(result.Pending, pending...)
		}
	}
	if rangeSaved.From != "" {
		if err := writeIBKRImport(ctx, tx, items, &result, &rangeSaved, changes); err != nil {
			return err
		}
	}
	job.Result = &result
	if err := storeTradeBackfill(ctx, tx, job); err != nil {
		return err
	}
	if err := finishReview(changes); err != nil {
		return err
	}
	return tx.Commit()
}

func readArchivedExecutions(ctx context.Context, tx *sql.Tx, key, account string, window tradeCoverage) ([]Fill, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM ibkr_trade_executions
		WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?`, key, account, window.Dates.From, window.Dates.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fills []Fill
	for rows.Next() {
		var payload string
		var execution Execution
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &execution); err != nil {
			return nil, err
		}
		fill, err := ParseIBKRFill(execution)
		if err != nil {
			return nil, err
		}
		fills = append(fills, fill)
	}
	return fills, rows.Err()
}

// CoversTrades requires a single archived window covering the full review period.
func (s *Service) CoversTrades(ctx context.Context, account string, dates calendar.Range) (bool, error) {
	return CoversTrades(ctx, s.db, account, dates)
}

func CoversTrades(ctx context.Context, reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, account string, dates calendar.Range) (bool, error) {
	job, err := readBackfill(ctx, reader)
	if err != nil || job == nil || job.Status == "running" || job.Status == "paused" {
		return false, err
	}
	for _, window := range tradeArchiveCoverage(job)[account] {
		if window.Dates.From <= dates.From && window.Dates.To >= dates.To {
			return true, nil
		}
	}
	return false, nil
}
