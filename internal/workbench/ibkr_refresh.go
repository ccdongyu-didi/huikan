package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"time"
)

const ibkrRefreshSchema = `CREATE TABLE IF NOT EXISTS ibkr_refresh (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	payload TEXT NOT NULL
)`

type ibkrRefreshStage struct {
	Kind    string            `json:"kind"`
	Status  string            `json:"status"`
	From    string            `json:"from,omitempty"`
	Through string            `json:"through,omitempty"`
	Count   int               `json:"count"`
	Result  *ibkrImportResult `json:"result,omitempty"`
	Error   string            `json:"error,omitempty"`
}

type ibkrRefresh struct {
	Status string             `json:"status"`
	Target string             `json:"target"`
	Stages []ibkrRefreshStage `json:"stages"`
}

func (s *service) readIBKRRefresh(ctx context.Context) (*ibkrRefresh, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM ibkr_refresh WHERE id=1`).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var job ibkrRefresh
	if err := json.Unmarshal([]byte(payload), &job); err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *service) saveIBKRRefresh(ctx context.Context, job *ibkrRefresh) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO ibkr_refresh VALUES (1, ?)
		ON CONFLICT(id) DO UPDATE SET payload=excluded.payload`, string(payload))
	return err
}

func (s *service) handleIBKRRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		job, err := s.readIBKRRefresh(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "无法读取增量更新状态")
			return
		}
		writeJSON(w, http.StatusOK, job)
	case http.MethodPost:
		if r.Header.Get("X-IBKR-Import") != "1" {
			writeError(w, http.StatusBadRequest, "请通过回看页面启动增量更新")
			return
		}
		job, err := s.startIBKRRefresh(r.Context(), false, r.URL.Query().Get("retry") == "failed")
		if err != nil {
			writeError(w, http.StatusServiceUnavailable, "无法启动 IBKR 增量更新")
			return
		}
		writeJSON(w, http.StatusAccepted, job)
	default:
		methodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *service) resumeIBKRRefresh() {
	if _, err := s.startIBKRRefresh(context.Background(), true, false); err != nil {
		log.Printf("resume IBKR refresh: %v", err)
	}
}

func (s *service) startIBKRRefresh(ctx context.Context, resumeOnly, retryFailed bool) (*ibkrRefresh, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	job, err := s.readIBKRRefresh(ctx)
	if err != nil {
		return nil, err
	}
	if s.refreshRunning || (resumeOnly && (job == nil || job.Status != "running")) {
		return job, nil
	}
	if !resumeOnly {
		if retryFailed && (job == nil || job.Status != "partial") {
			return job, nil
		}
		if retryFailed {
			job.Status = "running"
			for i, stage := range job.Stages {
				if stage.Status == "failed" {
					job.Stages[i] = ibkrRefreshStage{Kind: stage.Kind, Status: "pending"}
				}
			}
		} else {
			job = &ibkrRefresh{Status: "running", Target: historicalFlexRanges(time.Now())[0].To}
			for _, kind := range []string{"trades", "nav", "cash"} {
				job.Stages = append(job.Stages, ibkrRefreshStage{Kind: kind, Status: "pending"})
			}
			positions := ibkrRefreshStage{Kind: "positions", Status: "pending"}
			if _, err := loadPMCCPositionConfig(); err != nil {
				positions.Status, positions.Error = "skipped", err.Error()
			}
			job.Stages = append(job.Stages, positions)
		}
		if err := s.saveIBKRRefresh(ctx, job); err != nil {
			return nil, err
		}
	}
	reply := *job
	reply.Stages = slices.Clone(job.Stages)
	s.refreshRunning = true
	go s.runIBKRRefresh(job, downloadIncrementalFlexReport)
	return &reply, nil
}

func downloadIncrementalFlexReport(ctx context.Context, config flexCredentials, from, to time.Time) ([]byte, error) {
	// Pace requests that share a Flex token. An occasional HTTP 403 recovered on retry.
	var report []byte
	var err error
	for _, delay := range []time.Duration{2 * time.Second, 5 * time.Second} {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
		report, err = downloadFlexReport(ctx, config, from, to)
		if !errors.Is(err, errFlexForbidden) {
			break
		}
	}
	return report, err
}

func (s *service) runIBKRRefresh(job *ibkrRefresh, fetch flexReportFetcher) {
	defer func() {
		s.refreshMu.Lock()
		s.refreshRunning = false
		s.refreshMu.Unlock()
	}()
	ctx := context.Background()
	for i := range job.Stages {
		stage := &job.Stages[i]
		if stage.Status == "done" || stage.Status == "failed" || stage.Status == "skipped" {
			continue
		}
		stage.Status = "running"
		if err := s.saveIBKRRefresh(ctx, job); err != nil {
			log.Printf("save IBKR refresh progress: %v", err)
			return
		}
		if err := s.refreshIBKRStage(ctx, job.Target, stage, fetch); err != nil {
			stage.Status, stage.Error = "failed", err.Error()
			if errors.Is(err, errFlexUnavailable) {
				stage.Error = errFlexUnavailable.Error()
			}
		} else {
			stage.Status, stage.Error = "done", ""
		}
		if err := s.saveIBKRRefresh(ctx, job); err != nil {
			log.Printf("save IBKR refresh stage: %v", err)
			return
		}
		if stage.Status == "failed" {
			s.recordIBKRActivity(ctx, stage.Kind, "failed", stage.Error)
		} else if stage.Kind != "trades" {
			s.recordIBKRActivity(ctx, stage.Kind, "completed", stage.Through)
		}
	}
	job.Status = "completed"
	for _, stage := range job.Stages {
		if stage.Status == "failed" {
			job.Status = "partial"
			break
		}
	}
	if err := s.saveIBKRRefresh(ctx, job); err != nil {
		log.Printf("finish IBKR refresh: %v", err)
		return
	}
}

func incrementalFlexRanges(latest, target string) []reviewRange {
	end, _ := time.Parse(time.DateOnly, target)
	start := end.AddDate(0, 0, -29)
	if last, err := time.Parse(time.DateOnly, latest); err == nil {
		if last.After(end) {
			last = end
		}
		start = last.AddDate(0, 0, -6)
	}
	var ranges []reviewRange
	for !start.After(end) {
		batchEnd := start.AddDate(0, 0, 364)
		if batchEnd.After(end) {
			batchEnd = end
		}
		ranges = append(ranges, reviewRange{From: start.Format(time.DateOnly), To: batchEnd.Format(time.DateOnly)})
		start = batchEnd.AddDate(0, 0, 1)
	}
	return ranges
}

func (s *service) refreshIBKRStage(ctx context.Context, target string, stage *ibkrRefreshStage, fetch flexReportFetcher) error {
	var config flexCredentials
	var currency, latest string
	var err error
	var archive *tradeBackfill
	switch stage.Kind {
	case "positions":
		return s.refreshPMCCPositionStage(ctx, target, stage, fetch)
	case "trades":
		s.tradeBackfillMu.Lock()
		if s.tradeBackfillRunning {
			s.tradeBackfillMu.Unlock()
			return errors.New("历史成交正在回填，请完成后再更新增量成交")
		}
		s.tradeRefreshRunning = true
		s.tradeBackfillMu.Unlock()
		defer func() {
			s.tradeBackfillMu.Lock()
			s.tradeRefreshRunning = false
			s.tradeBackfillMu.Unlock()
		}()
		config = loadFlexCredentials()
		archive, err = s.readTradeBackfill(ctx)
		if err == nil && (archive == nil || archive.key != flexTradeKey(config)) {
			archive = &tradeBackfill{Status: "completed", key: flexTradeKey(config)}
		}
		if err == nil {
			for _, windows := range tradeArchiveCoverage(archive) {
				end := windows[len(windows)-1].dates.To
				if latest == "" || end < latest {
					latest = end
				}
			}
		}
	case "nav":
		s.navBackfillMu.Lock()
		if s.navBackfillRunning {
			s.navBackfillMu.Unlock()
			return errors.New("历史净值正在回填，请完成后再更新增量净值")
		}
		s.navRefreshRunning = true
		s.navBackfillMu.Unlock()
		defer func() {
			s.navBackfillMu.Lock()
			s.navRefreshRunning = false
			s.navBackfillMu.Unlock()
		}()
		config, currency = loadNAVConfig()
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
			SELECT MAX(report_date) AS latest FROM ibkr_daily_nav GROUP BY account, currency)`).Scan(&latest)
	case "cash":
		config, currency = loadCashFlowConfig()
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
			SELECT MAX(last_day) AS latest FROM ibkr_cash_flow_periods GROUP BY account, currency)`).Scan(&latest)
	default:
		return errors.New("无法识别增量任务类型")
	}
	if err != nil {
		log.Printf("read refresh coverage: %v", err)
		return errors.New("无法读取上次同步范围")
	}
	stage.Through = latest
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) {
		return errors.New("请先配置此项的 IBKR Flex Token 和 Query ID")
	}
	ranges := incrementalFlexRanges(latest, target)
	if stage.From == "" {
		stage.From = ranges[0].From
	}
	for _, dates := range ranges {
		report, err := fetchFlexHistoryBatch(ctx, config, dates, fetch)
		if err != nil {
			return err
		}
		switch stage.Kind {
		case "trades":
			result, count, err := s.applyIncrementalTrades(ctx, archive, report, dates)
			if err != nil {
				return err
			}
			stage.Count += count
			if stage.Result == nil {
				stage.Result = &ibkrImportResult{}
			}
			stage.Result.Imported += result.Imported
			stage.Result.Upgraded += result.Upgraded
			stage.Result.Duplicates += result.Duplicates
			stage.Result.Pending = append(stage.Result.Pending, result.Pending...)
			stage.Result.Conflicts = append(stage.Result.Conflicts, result.Conflicts...)
			stage.Through = dates.To
		case "nav":
			points, _, err := parseIBKRNAV(report, dates, currency)
			if err != nil {
				return err
			}
			if err := s.saveIBKRNAV(ctx, points); err != nil {
				log.Printf("save incremental NAV: %v", err)
				return errors.New("增量净值保存失败")
			}
			byAccount := make(map[ibkrAccountCurrency]string)
			for _, point := range points {
				key := ibkrAccountCurrency{Account: point.Account, Currency: point.Currency}
				byAccount[key] = max(byAccount[key], point.Date)
			}
			end := dates.To
			for _, date := range byAccount {
				end = min(end, date)
			}
			stage.Count += len(points)
			stage.Through = max(stage.Through, end)
		case "cash":
			periods, err := parseIBKRCashFlow(report, dates, currency)
			if err != nil {
				return err
			}
			for _, period := range periods {
				if period.Range.From > dates.From {
					return errors.New("资金报表未覆盖增量批次的起始日期")
				}
			}
			count, err := s.saveIBKRCashFlow(ctx, periods)
			if err != nil {
				log.Printf("save incremental cash flow: %v", err)
				return errors.New("增量资金流水保存失败")
			}
			end := dates.To
			for _, period := range periods {
				end = min(end, period.Range.To)
			}
			stage.Count += count
			stage.Through = max(stage.Through, end)
			if end < dates.To {
				return errors.New("资金报表尚未覆盖目标日期")
			}
		}
	}
	return nil
}

// Persist the incoming executions, updated coverage and derived closes atomically.
func (s *service) applyIncrementalTrades(ctx context.Context, archive *tradeBackfill, report []byte, dates reviewRange) (ibkrImportResult, int, error) {
	result := ibkrImportResult{}
	fills, accounts, skipped, err := parseTradeBackfillBatch(report, dates)
	if err != nil {
		return result, 0, err
	}
	known := tradeArchiveCoverage(archive)
	for account := range known {
		if !slices.Contains(accounts, account) {
			return result, 0, errors.New("增量报表缺少历史归档中的账户，请检查 Flex Query 的账户范围")
		}
	}
	batch := tradeBackfillBatch{Range: dates, Status: "done", Accounts: accounts}
	archive.Incremental = appendIncrementalTradeCoverage(archive.Incremental, batch)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, 0, err
	}
	defer tx.Rollback()
	if err := writeTradeArchive(ctx, tx, archive.key, dates, fills); err != nil {
		return result, 0, err
	}
	coverage := tradeArchiveCoverage(archive)
	result.Skipped = skipped
	var items []ibkrClosedTrade
	for _, account := range accounts {
		for _, window := range coverage[account] {
			if window.dates.To < dates.From || window.dates.From > dates.To {
				continue
			}
			history, err := readArchivedExecutions(ctx, tx, archive.key, account, window)
			if err != nil {
				return result, 0, err
			}
			history = slices.DeleteFunc(history, func(fill ibkrFill) bool {
				return fill.item.Date > dates.To || (window.afterGap && fill.source.Position == "O")
			})
			closed, open, pending, err := matchIBKR(history)
			if err != nil {
				return result, 0, err
			}
			for _, item := range closed {
				if item.Date >= dates.From {
					items = append(items, item)
				}
			}
			for _, item := range pending {
				if item.Date >= dates.From {
					result.Pending = append(result.Pending, item)
				}
			}
			result.OpenContracts += open
		}
	}
	if err := writeIBKRImport(ctx, tx, items, &result, &dates); err != nil {
		return result, 0, err
	}
	if err := storeTradeBackfill(ctx, tx, archive); err != nil {
		return result, 0, err
	}
	return result, len(fills), tx.Commit()
}

func appendIncrementalTradeCoverage(existing []tradeBackfillBatch, added tradeBackfillBatch) []tradeBackfillBatch {
	slices.Sort(added.Accounts)
	for i, batch := range existing {
		if !slices.Equal(batch.Accounts, added.Accounts) {
			continue
		}
		leftEnd, _ := time.Parse(time.DateOnly, min(batch.Range.To, added.Range.To))
		if max(batch.Range.From, added.Range.From) > leftEnd.AddDate(0, 0, 1).Format(time.DateOnly) {
			continue
		}
		existing[i].Range = reviewRange{From: min(batch.Range.From, added.Range.From), To: max(batch.Range.To, added.Range.To)}
		return existing
	}
	return append(existing, added)
}
