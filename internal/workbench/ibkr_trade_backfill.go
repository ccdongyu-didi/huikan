package workbench

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"
)

const ibkrTradeBackfillSchema = `
CREATE TABLE IF NOT EXISTS ibkr_trade_backfill (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	config_key TEXT NOT NULL,
	payload TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS ibkr_trade_executions (
	config_key TEXT NOT NULL,
	account TEXT NOT NULL,
	trade_id TEXT NOT NULL,
	trade_date TEXT NOT NULL,
	payload TEXT NOT NULL,
	PRIMARY KEY (config_key, account, trade_id)
);
CREATE INDEX IF NOT EXISTS ibkr_trade_execution_dates ON ibkr_trade_executions (config_key, trade_date);
`

type tradeBackfillBatch struct {
	Range      reviewRange `json:"range"`
	Status     string      `json:"status"`
	Executions int         `json:"executions"`
	Skipped    int         `json:"skipped"`
	Accounts   []string    `json:"accounts,omitempty"`
	Error      string      `json:"error,omitempty"`
}

type tradeBackfill struct {
	Status      string               `json:"status"`
	Batches     []tradeBackfillBatch `json:"batches"`
	Incremental []tradeBackfillBatch `json:"incremental,omitempty"`
	Result      *ibkrImportResult    `json:"result,omitempty"`
	First       string               `json:"first,omitempty"`
	Last        string               `json:"last,omitempty"`
	Error       string               `json:"error,omitempty"`
	key         string
}

func parseTradeBackfillBatch(data []byte, dates reviewRange) ([]ibkrFill, []string, int, error) {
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
		if !slices.Contains(accounts, statement.Account) {
			accounts = append(accounts, statement.Account)
		}
	}
	seen := make(map[[2]string]ibkrExecution)
	fills, skipped, err := parseIBKRExecutions(report, seen)
	if err != nil {
		return nil, nil, 0, err
	}
	for i := range fills {
		fill := &fills[i]
		fill.source = seen[[2]string{fill.source.Account, fill.id}]
		if fill.item.Date < dates.From || fill.item.Date > dates.To || !slices.Contains(accounts, fill.source.Account) {
			return nil, nil, 0, errors.New("报表含请求区间外的成交或账户范围不一致")
		}
	}
	return fills, accounts, skipped, nil
}

func (s *service) readTradeBackfill(ctx context.Context) (*tradeBackfill, error) {
	var payload string
	job := &tradeBackfill{}
	err := s.db.QueryRowContext(ctx, `SELECT config_key, payload FROM ibkr_trade_backfill WHERE id=1`).Scan(&job.key, &payload)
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

func storeTradeBackfill(ctx context.Context, tx *sql.Tx, job *tradeBackfill) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO ibkr_trade_backfill VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET config_key=excluded.config_key, payload=excluded.payload`, job.key, string(payload))
	return err
}

func (s *service) saveTradeBackfillBatch(ctx context.Context, job *tradeBackfill, batch *tradeBackfillBatch, fills []ibkrFill) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if batch != nil && batch.Status == "done" {
		if err := writeTradeArchive(ctx, tx, job.key, batch.Range, fills); err != nil {
			return err
		}
	}
	if err := storeTradeBackfill(ctx, tx, job); err != nil {
		return err
	}
	return tx.Commit()
}

func writeTradeArchive(ctx context.Context, tx *sql.Tx, key string, dates reviewRange, fills []ibkrFill) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM ibkr_trade_executions
		WHERE config_key=? AND trade_date BETWEEN ? AND ?`, key, dates.From, dates.To); err != nil {
		return err
	}
	for _, fill := range fills {
		payload, err := json.Marshal(fill.source)
		if err != nil {
			return err
		}
		// A repeated execution in a different batch is an inconsistent report, not a new fill.
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_trade_executions VALUES (?, ?, ?, ?, ?)`,
			key, fill.source.Account, fill.id, fill.item.Date, string(payload)); err != nil {
			return err
		}
	}
	return nil
}

func (s *service) handleTradeBackfill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		job, err := s.readTradeBackfill(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取历史成交同步进度")
			return
		}
		writeJSON(w, http.StatusOK, publicTradeBackfill(job))
	case http.MethodPost:
		if r.Header.Get("X-IBKR-Import") != "1" {
			writeError(w, http.StatusBadRequest, "请通过成交导入页面发起同步")
			return
		}
		job, err := s.startTradeBackfill(r.Context(), false)
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		writeJSON(w, http.StatusAccepted, publicTradeBackfill(job))
	default:
		methodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func publicTradeBackfill(job *tradeBackfill) *tradeBackfill {
	if job == nil {
		return nil
	}
	result := *job
	result.Incremental = nil
	result.Batches = append([]tradeBackfillBatch(nil), job.Batches...)
	for i := range result.Batches {
		result.Batches[i].Accounts = nil
	}
	return &result
}

func (s *service) resumeTradeBackfill() {
	if _, err := s.startTradeBackfill(context.Background(), true); err != nil {
		log.Printf("resume trade backfill: %v", err)
	}
}

func (s *service) startTradeBackfill(ctx context.Context, resumeOnly bool) (*tradeBackfill, error) {
	s.tradeBackfillMu.Lock()
	defer s.tradeBackfillMu.Unlock()
	job, err := s.readTradeBackfill(ctx)
	if err != nil {
		return nil, errors.New("无法读取历史成交同步进度")
	}
	if s.tradeRefreshRunning {
		return nil, errors.New("正在更新增量成交，请完成后再回填")
	}
	if s.tradeBackfillRunning || (resumeOnly && (job == nil || job.Status != "running")) {
		return job, nil
	}
	config := loadFlexCredentials()
	key := flexTradeKey(config)
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) || (resumeOnly && job.key != key) {
		if resumeOnly {
			job.Status, job.Error = "paused", "Flex 配置已变更，请核对后重新开始"
			return job, s.saveTradeBackfillBatch(ctx, job, nil, nil)
		}
		return nil, errors.New("请先配置 IBKR 成交 Flex Token 和 Query ID")
	}
	if job == nil || job.Status == "completed" || key != job.key {
		var incremental []tradeBackfillBatch
		if job != nil && job.key == key {
			incremental = job.Incremental
		}
		job = &tradeBackfill{key: key, Incremental: incremental}
		for _, dates := range historicalFlexRanges(time.Now()) {
			job.Batches = append(job.Batches, tradeBackfillBatch{Range: dates, Status: "pending"})
		}
	} else if !resumeOnly {
		for i := range job.Batches {
			if job.Batches[i].Status == "failed" {
				job.Batches[i].Status, job.Batches[i].Error = "pending", ""
			}
		}
	}
	job.Status, job.Error = "running", ""
	if err := s.saveTradeBackfillBatch(ctx, job, nil, nil); err != nil {
		return nil, errors.New("无法保存历史成交同步任务")
	}
	reply := publicTradeBackfill(job)
	s.tradeBackfillRunning = true
	go s.runTradeBackfill(job, config, downloadFlexReport)
	return reply, nil
}

func (s *service) runTradeBackfill(job *tradeBackfill, config flexCredentials, fetch flexReportFetcher) {
	defer func() {
		s.tradeBackfillMu.Lock()
		s.tradeBackfillRunning = false
		s.tradeBackfillMu.Unlock()
	}()
	ctx := context.Background()
	for i := range job.Batches {
		batch := &job.Batches[i]
		if batch.Status != "pending" {
			continue
		}
		data, err := fetchFlexHistoryBatch(ctx, config, batch.Range, fetch)
		var fills []ibkrFill
		if err == nil {
			fills, batch.Accounts, batch.Skipped, err = parseTradeBackfillBatch(data, batch.Range)
		}
		if err != nil {
			batch.Status, batch.Error = "failed", err.Error()
			if errors.Is(err, errFlexUnavailable) {
				batch.Error = errFlexUnavailable.Error()
			}
		} else {
			batch.Status, batch.Executions = "done", len(fills)
		}
		if err := s.saveTradeBackfillBatch(ctx, job, batch, fills); err != nil {
			s.pauseTradeBackfill(ctx, err)
			return
		}
	}
	if err := s.applyTradeBackfill(ctx, job); err != nil {
		s.pauseTradeBackfill(ctx, err)
		return
	}
	if job.Status == "partial" {
		s.recordIBKRActivity(ctx, "trade-history", job.Status, "")
	}
}

func (s *service) pauseTradeBackfill(ctx context.Context, cause error) {
	log.Printf("trade backfill: %v", cause)
	saved, err := s.readTradeBackfill(ctx)
	if err == nil && saved != nil {
		saved.Status, saved.Error = "paused", "保存或配对未完成，可继续任务"
		if err := s.saveTradeBackfillBatch(ctx, saved, nil, nil); err != nil {
			log.Printf("pause trade backfill: %v", err)
		}
	}
}

type tradeCoverage struct {
	dates    reviewRange
	afterGap bool
}

func flexTradeKey(config flexCredentials) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(config.QueryID)))
}

func tradeBackfillCoverage(batches []tradeBackfillBatch) map[string][]tradeCoverage {
	byAccount := make(map[string][]reviewRange)
	for _, batch := range batches {
		if batch.Status == "done" {
			for _, account := range batch.Accounts {
				byAccount[account] = append(byAccount[account], batch.Range)
			}
		}
	}
	coverage := make(map[string][]tradeCoverage)
	for account, ranges := range byAccount {
		slices.SortFunc(ranges, func(a, b reviewRange) int {
			return strings.Compare(a.From, b.From)
		})
		var windows []tradeCoverage
		for _, dates := range ranges {
			if len(windows) > 0 {
				last := &windows[len(windows)-1]
				end, _ := time.Parse(time.DateOnly, last.dates.To)
				if dates.From <= end.AddDate(0, 0, 1).Format(time.DateOnly) {
					last.dates.To = max(last.dates.To, dates.To)
					continue
				}
			}
			windows = append(windows, tradeCoverage{dates: dates, afterGap: len(windows) > 0})
		}
		coverage[account] = windows
	}
	return coverage
}

func tradeArchiveCoverage(job *tradeBackfill) map[string][]tradeCoverage {
	return tradeBackfillCoverage(append(slices.Clone(job.Batches), job.Incremental...))
}

func (s *service) applyTradeBackfill(ctx context.Context, job *tradeBackfill) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result := ibkrImportResult{}
	var items []ibkrClosedTrade
	rangeSaved := reviewRange{}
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
			fills, err := readArchivedExecutions(ctx, tx, job.key, account, window)
			if err != nil {
				return err
			}
			for _, fill := range fills {
				if job.First == "" || fill.item.Date < job.First {
					job.First = fill.item.Date
				}
				job.Last = max(job.Last, fill.item.Date)
			}
			if window.afterGap {
				// Existing inventory at a mid-history gap is unknown; use broker P/L or leave the close pending.
				fills = slices.DeleteFunc(fills, func(fill ibkrFill) bool { return fill.source.Position == "O" })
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
		if err := writeIBKRImport(ctx, tx, items, &result, &rangeSaved); err != nil {
			return err
		}
	}
	job.Result = &result
	if err := storeTradeBackfill(ctx, tx, job); err != nil {
		return err
	}
	return tx.Commit()
}

func readArchivedExecutions(ctx context.Context, tx *sql.Tx, key, account string, window tradeCoverage) ([]ibkrFill, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM ibkr_trade_executions
		WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?`, key, account, window.dates.From, window.dates.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var fills []ibkrFill
	for rows.Next() {
		var payload string
		var execution ibkrExecution
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &execution); err != nil {
			return nil, err
		}
		fill, err := parseIBKRFill(execution)
		if err != nil {
			return nil, err
		}
		fills = append(fills, fill)
	}
	return fills, rows.Err()
}
