package ingestion

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"slices"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
)

type RefreshStage struct {
	Kind         string         `json:"kind"`
	Status       string         `json:"status"`
	From         string         `json:"from,omitempty"`
	RequestTo    string         `json:"requestTo,omitempty"`
	BatchThrough string         `json:"batchThrough,omitempty"`
	Through      string         `json:"through,omitempty"`
	Count        int            `json:"count"`
	Result       *ImportResult  `json:"result,omitempty"`
	Receipts     []ScopeReceipt `json:"receipts,omitempty"`
	Error        string         `json:"error,omitempty"`
}

type ScopeReceipt struct {
	AccountCurrency
	Through string `json:"through"`
}

func (stage *RefreshStage) noteReceipt(scope AccountCurrency, date string) {
	for i := range stage.Receipts {
		if stage.Receipts[i].AccountCurrency == scope {
			stage.Receipts[i].Through = max(stage.Receipts[i].Through, date)
			return
		}
	}
	stage.Receipts = append(stage.Receipts, ScopeReceipt{scope, date})
	slices.SortFunc(stage.Receipts, func(a, b ScopeReceipt) int {
		return cmp.Or(cmp.Compare(a.Account, b.Account), cmp.Compare(a.Currency, b.Currency))
	})
}

type Refresh struct {
	RunRef
	RetryKinds []string       `json:"retryKinds,omitempty"`
	Status     string         `json:"status"`
	Target     string         `json:"target"`
	Stages     []RefreshStage `json:"stages"`
}

func (s *Service) ReadIBKRRefresh(ctx context.Context) (*Refresh, error) {
	var payload string
	err := s.db.QueryRowContext(ctx, `SELECT payload FROM ibkr_refresh WHERE id=1`).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var job Refresh
	if err := json.Unmarshal([]byte(payload), &job); err != nil {
		return nil, err
	}
	return &job, nil
}

func (s *Service) SaveIBKRRefresh(ctx context.Context, job *Refresh) error {
	payload, err := json.Marshal(job)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `INSERT INTO ibkr_refresh VALUES (1, ?)
		AS incoming ON DUPLICATE KEY UPDATE payload=incoming.payload`, string(payload))
	if err != nil {
		return err
	}
	if err := saveIBKRRun(ctx, tx, job.RunRef, "refresh", payload); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) resumeIBKRRefresh() {
	if _, err := s.StartIBKRRefresh(context.Background(), true, false); err != nil {
		log.Printf("resume IBKR refresh: %v", err)
	}
}

func (s *Service) StartIBKRRefresh(ctx context.Context, resumeOnly, retryFailed bool) (*Refresh, error) {
	return s.StartIBKRRefreshSelection(ctx, resumeOnly, retryFailed, "", "", downloadIncrementalFlexReport)
}

func (s *Service) StartIBKRRefreshSelection(ctx context.Context, resumeOnly, retry bool, id, kind string, fetch FlexReportFetcher) (*Refresh, error) {
	s.refreshMu.Lock()
	defer s.refreshMu.Unlock()
	job, err := s.ReadIBKRRefresh(ctx)
	if err != nil {
		return nil, err
	}
	if s.refreshRunning {
		if id != "" && (job == nil || job.ID != id) {
			return nil, errIBKRRunBusy
		}
		return job, nil
	}
	if resumeOnly && (job == nil || job.Status != "running") {
		return job, nil
	}
	switch {
	case resumeOnly:
		if job.ID == "" {
			job.Begin()
		}
	case retry:
		if id != "" && (job == nil || job.ID != id) {
			job, err = s.readIBKRRefreshRun(ctx, id)
			if err != nil {
				return nil, err
			}
		}
		if job == nil || job.Status == "running" {
			return nil, ErrIBKRRunNoRetry
		}
		if job.ID == "" {
			job.Begin()
			if err := s.SaveIBKRRefresh(ctx, job); err != nil {
				return nil, err
			}
		}
		job.RetryKinds = nil
		for i, stage := range job.Stages {
			if (kind == "" || stage.Kind == kind) && (stage.Status == "failed" || stage.Status == "skipped") {
				if !ibkrRefreshConfigured(stage.Kind) && (stage.Status == "skipped" || stage.Error == errIBKRRefreshConfig.Error()) {
					continue
				}
				job.Stages[i].Status, job.Stages[i].Error = "pending", ""
				job.Stages[i].Count, job.Stages[i].Result = 0, nil
				job.Stages[i].Receipts = nil
				job.Stages[i].BatchThrough = ""
				job.RetryKinds = append(job.RetryKinds, stage.Kind)
			}
		}
		if len(job.RetryKinds) == 0 {
			return nil, ErrIBKRRunNoRetry
		}
		job.Status = "running"
		job.Begin()
	default:
		job = &Refresh{Status: "running", Target: historicalFlexRanges(time.Now())[0].To}
		for _, kind := range []string{"trades", "nav", "cash", "positions"} {
			job.Stages = append(job.Stages, RefreshStage{Kind: kind, Status: "pending"})
		}
		job.Begin()
	}
	if err := s.SaveIBKRRefresh(ctx, job); err != nil {
		return nil, err
	}
	reply := *job
	reply.Stages = slices.Clone(job.Stages)
	for i := range reply.Stages {
		stage := &reply.Stages[i]
		stage.Receipts = slices.Clone(stage.Receipts)
		if stage.Result != nil {
			result := *stage.Result
			result.Pending = slices.Clone(result.Pending)
			result.Conflicts = slices.Clone(result.Conflicts)
			stage.Result = &result
		}
	}
	s.refreshRunning = true
	go s.RunIBKRRefresh(job, fetch)
	return &reply, nil
}

var errIBKRRefreshConfig = errors.New("请先配置此项的 IBKR Flex Token 和 Query ID")

func ibkrRefreshConfigured(kind string) bool {
	switch kind {
	case "trades":
		return flexConfigured(loadFlexCredentials())
	case "nav":
		config, _ := loadNAVConfig()
		return flexConfigured(config)
	case "cash":
		config, _ := loadCashFlowConfig()
		return flexConfigured(config)
	case "positions":
		_, err := loadPositionConfig()
		return err == nil
	default:
		return true
	}
}

func downloadIncrementalFlexReport(ctx context.Context, config FlexCredentials, from, to time.Time) ([]byte, error) {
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

func (s *Service) RunIBKRRefresh(job *Refresh, fetch FlexReportFetcher) {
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
		if stage.RequestTo == "" {
			stage.RequestTo = job.Target
			if stage.Kind == "positions" {
				stage.RequestTo = ibkrPositionTarget(job.Target, latestCompletedSession())
			}
		}
		if err := s.SaveIBKRRefresh(ctx, job); err != nil {
			log.Printf("save IBKR refresh progress: %v", err)
			return
		}
		if !ibkrRefreshConfigured(stage.Kind) {
			stage.Status, stage.Error = "skipped", errIBKRRefreshConfig.Error()
		} else if err := s.refreshIBKRStage(ctx, stage.RequestTo, stage, func(ctx context.Context, config FlexCredentials, from, to time.Time) ([]byte, error) {
			if err := s.SaveIBKRRefresh(ctx, job); err != nil {
				log.Printf("checkpoint IBKR refresh range: %v", err)
				return nil, errors.New("无法保存同步进度，请稍后重试")
			}
			return fetch(ctx, config, from, to)
		}); err != nil {
			stage.Status, stage.Error = "failed", err.Error()
			if errors.Is(err, ErrFlexUnavailable) {
				stage.Error = ErrFlexUnavailable.Error()
			}
		} else {
			stage.Status, stage.Error = "done", ""
		}
		if err := s.SaveIBKRRefresh(ctx, job); err != nil {
			log.Printf("save IBKR refresh stage: %v", err)
			return
		}
		if stage.Status == "failed" {
			s.RecordIBKRActivity(ctx, stage.Kind, "failed", stage.Error)
		} else if stage.Status == "done" && stage.Kind != "trades" {
			s.RecordIBKRActivity(ctx, stage.Kind, "completed", stage.Through)
		}
	}
	job.Status = "completed"
	for _, stage := range job.Stages {
		if stage.Status == "failed" || stage.Status == "skipped" {
			job.Status = "partial"
			break
		}
	}
	if err := s.SaveIBKRRefresh(ctx, job); err != nil {
		log.Printf("finish IBKR refresh: %v", err)
		return
	}
}

func incrementalFlexRanges(latest, target string) []calendar.Range {
	end, _ := time.Parse(time.DateOnly, target)
	start := end.AddDate(0, 0, -29)
	if last, err := time.Parse(time.DateOnly, latest); err == nil {
		if last.After(end) {
			last = end
		}
		start = last.AddDate(0, 0, -6)
	}
	return splitIBKRRefreshRanges(start.Format(time.DateOnly), target)
}

func splitIBKRRefreshRanges(from, target string) []calendar.Range {
	start, _ := time.Parse(time.DateOnly, from)
	end, _ := time.Parse(time.DateOnly, target)
	var ranges []calendar.Range
	for !start.After(end) {
		batchEnd := start.AddDate(0, 0, 364)
		if batchEnd.After(end) {
			batchEnd = end
		}
		ranges = append(ranges, calendar.Range{From: start.Format(time.DateOnly), To: batchEnd.Format(time.DateOnly)})
		start = batchEnd.AddDate(0, 0, 1)
	}
	return ranges
}

func (s *Service) refreshIBKRStage(ctx context.Context, target string, stage *RefreshStage, fetch FlexReportFetcher) error {
	release, err := s.lockIBKRReport(stage.Kind)
	if err != nil {
		return err
	}
	defer release()
	var config FlexCredentials
	var currency, latest string
	var archive *TradeBackfill
	switch stage.Kind {
	case "positions":
		return s.refreshPositionStage(ctx, target, stage, fetch)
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
		archive, err = s.ReadTradeBackfill(ctx)
		if err == nil && (archive == nil || archive.ConfigKey != flexTradeKey(config)) {
			archive = &TradeBackfill{Status: "completed", ConfigKey: flexTradeKey(config)}
		}
		if err == nil {
			for _, windows := range tradeArchiveCoverage(archive) {
				end := windows[len(windows)-1].Dates.To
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
			SELECT MAX(report_date) AS latest FROM ibkr_daily_nav GROUP BY account, currency) AS coverage`).Scan(&latest)
	case "cash":
		config, currency = loadCashFlowConfig()
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
			SELECT MAX(last_day) AS latest FROM ibkr_cash_flow_periods GROUP BY account, currency) AS coverage`).Scan(&latest)
	default:
		return errors.New("无法识别增量任务类型")
	}
	if err != nil {
		log.Printf("read refresh coverage: %v", err)
		return errors.New("无法读取上次同步范围")
	}
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) {
		return errIBKRRefreshConfig
	}
	ranges := incrementalFlexRanges(latest, target)
	if stage.From == "" {
		stage.From = ranges[0].From
	} else {
		ranges = splitIBKRRefreshRanges(stage.From, target)
	}
	for _, dates := range ranges {
		if dates.To <= stage.BatchThrough {
			continue
		}
		report, err := fetchFlexHistoryBatch(ctx, config, dates, fetch)
		if err != nil {
			return err
		}
		switch stage.Kind {
		case "trades":
			result, count, accounts, err := s.applyIncrementalTrades(ctx, archive, report, dates)
			if err != nil {
				return err
			}
			stage.Count += count
			if stage.Result == nil {
				stage.Result = &ImportResult{}
			}
			stage.Result.Imported += result.Imported
			stage.Result.Upgraded += result.Upgraded
			stage.Result.Duplicates += result.Duplicates
			stage.Result.Pending = append(stage.Result.Pending, result.Pending...)
			stage.Result.Conflicts = append(stage.Result.Conflicts, result.Conflicts...)
			stage.Through = dates.To
			for _, account := range accounts {
				stage.noteReceipt(AccountCurrency{Account: account}, dates.To)
			}
		case "nav":
			points, _, err := ParseIBKRNAV(report, dates, currency)
			if err != nil {
				return err
			}
			if err := accounts.SaveNAV(ctx, s.db, points); err != nil {
				log.Printf("save incremental NAV: %v", err)
				return errors.New("增量净值保存失败")
			}
			byAccount := make(map[AccountCurrency]string)
			for _, point := range points {
				key := AccountCurrency{Account: point.Account, Currency: point.Currency}
				byAccount[key] = max(byAccount[key], point.Date)
			}
			end := dates.To
			for scope, date := range byAccount {
				stage.noteReceipt(scope, date)
				end = min(end, date)
			}
			stage.Count += len(points)
			stage.Through = end
			if dates.To == target && end < ibkrPositionTarget(target, target) {
				return errors.New("净值报表尚未覆盖目标日期")
			}
		case "cash":
			periods, err := ParseIBKRCashFlow(report, dates, currency)
			if err != nil {
				return err
			}
			for _, period := range periods {
				if period.Range.From > dates.From {
					return errors.New("资金报表未覆盖增量批次的起始日期")
				}
			}
			count, err := accounts.SaveCashFlow(ctx, s.db, periods)
			if err != nil {
				log.Printf("save incremental cash flow: %v", err)
				return errors.New("增量资金流水保存失败")
			}
			end := dates.To
			for _, period := range periods {
				stage.noteReceipt(period.AccountCurrency, period.Range.To)
				end = min(end, period.Range.To)
			}
			stage.Count += count
			stage.Through = max(stage.Through, end)
			if end < dates.To {
				return errors.New("资金报表尚未覆盖目标日期")
			}
		}
		stage.BatchThrough = dates.To
	}
	return nil
}

// Persist the incoming executions, updated coverage and derived closes atomically.
func (s *Service) applyIncrementalTrades(ctx context.Context, archive *TradeBackfill, report []byte, dates calendar.Range) (ImportResult, int, []string, error) {
	result := ImportResult{}
	fills, accounts, skipped, err := ParseTradeBackfillBatch(report, dates)
	if err != nil {
		return result, 0, nil, err
	}
	known := tradeArchiveCoverage(archive)
	for account := range known {
		if !slices.Contains(accounts, account) {
			return result, 0, nil, errors.New("增量报表缺少历史归档中的账户，请检查 Flex Query 的账户范围")
		}
	}
	batch := TradeBackfillBatch{Range: dates, Status: "done", Accounts: accounts}
	archive.Incremental = appendIncrementalTradeCoverage(archive.Incremental, batch)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, 0, nil, err
	}
	defer tx.Rollback()
	if err := writeTradeArchive(ctx, tx, archive.ConfigKey, dates, fills); err != nil {
		return result, 0, nil, err
	}
	coverage := tradeArchiveCoverage(archive)
	result.Skipped = skipped
	var items []ibkrClosedTrade
	for _, account := range accounts {
		for _, window := range coverage[account] {
			if window.Dates.To < dates.From || window.Dates.From > dates.To {
				continue
			}
			history, err := readArchivedExecutions(ctx, tx, archive.ConfigKey, account, window)
			if err != nil {
				return result, 0, nil, err
			}
			history = slices.DeleteFunc(history, func(fill Fill) bool {
				return fill.Item.Date > dates.To || (window.afterGap && fill.Source.Position == "O")
			})
			closed, open, pending, err := matchIBKR(history)
			if err != nil {
				return result, 0, nil, err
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
		return result, 0, nil, err
	}
	if err := storeTradeBackfill(ctx, tx, archive); err != nil {
		return result, 0, nil, err
	}
	return result, len(fills), accounts, tx.Commit()
}

func appendIncrementalTradeCoverage(existing []TradeBackfillBatch, added TradeBackfillBatch) []TradeBackfillBatch {
	slices.Sort(added.Accounts)
	for i, batch := range existing {
		if !slices.Equal(batch.Accounts, added.Accounts) {
			continue
		}
		leftEnd, _ := time.Parse(time.DateOnly, min(batch.Range.To, added.Range.To))
		if max(batch.Range.From, added.Range.From) > leftEnd.AddDate(0, 0, 1).Format(time.DateOnly) {
			continue
		}
		existing[i].Range = calendar.Range{From: min(batch.Range.From, added.Range.From), To: max(batch.Range.To, added.Range.To)}
		return existing
	}
	return append(existing, added)
}
