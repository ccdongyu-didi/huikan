package ingestion

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"log"
	"slices"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
)

type RefreshStage struct {
	scope        string
	PauseReason  string         `json:"pauseReason,omitempty"`
	Kind         string         `json:"kind"`
	Status       string         `json:"status"`
	From         string         `json:"from,omitempty"`
	RequestTo    string         `json:"requestTo,omitempty"`
	BatchThrough string         `json:"batchThrough,omitempty"`
	Through      string         `json:"through,omitempty"`
	Count        int            `json:"count"`
	PartialCount int            `json:"partialCount,omitempty"`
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
	ConfiguredKinds []string `json:"configuredKinds,omitempty"`
	UnknownScope    bool     `json:"unknownScope,omitempty"`
	RunRef
	RetryKinds []string       `json:"retryKinds,omitempty"`
	Status     string         `json:"status"`
	Target     string         `json:"target"`
	Stages     []RefreshStage `json:"stages"`
}

func (s *Service) resumeIBKRRefresh() {
	if _, err := s.StartIBKRRefresh(context.Background(), true, false); err != nil {
		log.Printf("resume IBKR refresh: %v", err)
	}
}

func (s *Service) StartIBKRRefresh(ctx context.Context, resumeOnly, retryFailed bool) (*Refresh, error) {
	return s.StartIBKRRefreshSelection(ctx, resumeOnly, retryFailed, "", "", nil)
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
	if retry && id != "" && (job == nil || job.ID != id) {
		job, err = s.readIBKRRefreshRun(ctx, id)
		if err != nil {
			return nil, err
		}
	}
	if retry && (job == nil || job.Status == "running") {
		return nil, ErrIBKRRunNoRetry
	}
	snap, release, err := s.beginFlex(ctx)
	if err != nil {
		if !resumeOnly && !retry || err == errFlexDenied {
			return nil, err
		}
		if retry && !s.prepareRetry(job, kind, flexSnapshot{}) {
			return nil, ErrIBKRRunNoRetry
		}
		if job.ID == "" {
			job.Begin()
		}
		for i := range job.Stages {
			stage := &job.Stages[i]
			if stage.Status == "pending" || stage.Status == "running" {
				if stage.scope == "" || err == errFlexUnconfigured {
					stage.pause("scope", errFlexScope.Error())
				} else {
					stage.pause("connection", err.Error())
				}
			}
		}
		job.finish()
		return job, s.SaveIBKRRefresh(ctx, job)
	}
	started := false
	defer func() {
		if !started {
			release()
		}
	}()
	switch {
	case resumeOnly:
		if job.ID == "" {
			job.Begin()
		}
	case retry:
		if !s.prepareRetry(job, kind, snap) {
			return nil, ErrIBKRRunNoRetry
		}
	default:
		job = s.planRefresh(snap, historicalFlexRanges(time.Now())[0].To)
	}
	if err := s.SaveIBKRRefresh(ctx, job); err != nil {
		return nil, err
	}
	reply := *job
	reply.Stages = slices.Clone(job.Stages)
	for i := range reply.Stages {
		reply.Stages[i] = reply.Stages[i].clone()
	}
	s.refreshRunning = true
	started = true
	go s.runIBKRRefresh(job, snap, fetch, release)
	return &reply, nil
}

var errIBKRRefreshConfig = errors.New("请先配置此项的 IBKR Flex Token 和 Query ID")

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

// RunIBKRRefresh executes a new, explicit selection synchronously. Recovery
// always uses StartIBKRRefreshSelection and the stored scope.
func (s *Service) RunIBKRRefresh(job *Refresh, fetch FlexReportFetcher) {
	s.refreshMu.Lock()
	if job.ID != "" || s.refreshRunning {
		s.refreshMu.Unlock()
		return
	}
	snap, release, err := s.beginFlex(context.Background())
	if err != nil {
		s.refreshMu.Unlock()
		return
	}
	s.refreshRunning = true
	s.refreshMu.Unlock()
	job.Begin()
	for i := range job.Stages {
		stage := &job.Stages[i]
		stage.scope = snap.scopeKey(stage.Kind)
		if stage.scope != "" {
			job.ConfiguredKinds = append(job.ConfiguredKinds, stage.Kind)
		}
	}
	s.runIBKRRefresh(job, snap, fetch, release)
}

func (s *Service) runIBKRRefresh(job *Refresh, snap flexSnapshot, fetch FlexReportFetcher, release func()) {
	fetch = s.fetcher(fetch, true)
	defer func() {
		s.refreshMu.Lock()
		release()
		s.refreshRunning = false
		s.refreshMu.Unlock()
	}()
	ctx := context.Background()
	// Reserve the selected reports and freeze all dates before the first
	// download. A later stage must not pick a new cursor after a restart.
	var archive *TradeBackfill
	for i := range job.Stages {
		stage := &job.Stages[i]
		if stage.Status != "pending" && stage.Status != "running" {
			continue
		}
		if stage.scope == "" || stage.scope != snap.scopeKey(stage.Kind) {
			stage.pause("scope", errFlexScope.Error())
			continue
		}
		unlock, err := s.lockIBKRReport(stage.Kind)
		if err == nil {
			defer unlock()
			var planned *TradeBackfill
			planned, err = s.planStageDates(ctx, job, stage, snap)
			if planned != nil {
				archive = planned
			}
		}
		if err != nil {
			stage.Status, stage.Error = "failed", err.Error()
			s.RecordIBKRActivity(ctx, stage.Kind, "failed", stage.Error)
		}
	}
	for i := range job.Stages {
		stage := &job.Stages[i]
		if stage.Status != "pending" && stage.Status != "running" {
			continue
		}
		stage.Status = "running"
		if err := s.SaveIBKRRefresh(ctx, job); err != nil {
			log.Printf("save IBKR refresh progress: %v", err)
			return
		}
		if err := s.refreshIBKRStage(ctx, job, stage, snap, archive, fetch); err != nil {
			stage.Status, stage.Error = "failed", err.Error()
			if errors.Is(err, errFlexScope) {
				stage.pause("scope", errFlexScope.Error())
			}
			if errors.Is(err, ErrFlexUnavailable) {
				stage.Error = ErrFlexUnavailable.Error()
			}
		} else {
			stage.Status, stage.Error = "done", ""
			s.markVerified(ctx, snap, stage.Kind)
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
	job.finish()
	if err := s.SaveIBKRRefresh(ctx, job); err != nil {
		log.Printf("finish IBKR refresh: %v", err)
		return
	}
}

func incrementalFlexStart(latest, target string) string {
	end, _ := time.Parse(time.DateOnly, target)
	start := end.AddDate(0, 0, -29)
	if last, err := time.Parse(time.DateOnly, latest); err == nil {
		if last.After(end) {
			last = end
		}
		start = last.AddDate(0, 0, -6)
	}
	return start.Format(time.DateOnly)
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

func (s *Service) planStageDates(ctx context.Context, job *Refresh, stage *RefreshStage, snap flexSnapshot) (*TradeBackfill, error) {
	if stage.RequestTo == "" {
		stage.RequestTo = job.Target
		if stage.Kind == "positions" {
			stage.RequestTo = ibkrPositionTarget(job.Target, latestCompletedSession())
		}
	}
	if _, err := time.Parse(time.DateOnly, stage.RequestTo); err != nil {
		return nil, errors.New("同步目标日期无效")
	}
	if stage.From != "" {
		if _, err := time.Parse(time.DateOnly, stage.From); err != nil || stage.From > stage.RequestTo {
			return nil, errors.New("同步起始日期无效")
		}
	}
	if stage.Kind == "positions" {
		if stage.From == "" {
			stage.From = stage.RequestTo
		}
		return nil, nil
	}
	var archive *TradeBackfill
	var latest string
	var reset bool
	var err error
	if stage.From == "" || stage.Kind == "trades" && len(stage.Receipts) == 0 {
		latest, reset, err = s.latestFlexDate(ctx, stage)
	}
	if err == nil && stage.Kind == "nav" && stage.From == "" && latest == "" && !reset && s.flex.binding == adminBinding {
		latest, err = s.backfillNAVThrough(ctx, snap)
	}
	if err == nil && stage.Kind == "trades" {
		// Only archived executions are suitable for pairing incremental closes.
		// After a scope change the new task must establish its own archive.
		if !reset {
			archive, err = s.ReadTradeBackfill(ctx)
		}
		key := flexTradeKey(snap.credentials("trades"))
		if archive == nil || archive.ConfigKey != key {
			archive = &TradeBackfill{Status: "completed", ConfigKey: key}
		}
		latest = ""
		for _, windows := range tradeArchiveCoverage(archive) {
			end := windows[len(windows)-1].Dates.To
			if latest == "" || end < latest {
				latest = end
			}
		}
	}
	if err != nil {
		log.Printf("read refresh coverage: %v", err)
		return nil, errors.New("无法读取上次同步范围")
	}
	if stage.From == "" {
		stage.From = incrementalFlexStart(latest, stage.RequestTo)
	}
	return archive, nil
}

func (s *Service) refreshIBKRStage(ctx context.Context, job *Refresh, stage *RefreshStage, snap flexSnapshot, archive *TradeBackfill, fetch FlexReportFetcher) error {
	config, currency := snap.credentials(stage.Kind), snap.currency(stage.Kind)
	if stage.Kind == "positions" {
		return s.refreshPositionStage(ctx, job, stage, config, fetch)
	}
	ranges := splitIBKRRefreshRanges(stage.From, stage.RequestTo)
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
			err = s.saveTradeRefresh(ctx, job, stage, archive, report, dates)
		case "nav":
			points, _, parseErr := ParseIBKRNAV(report, dates, currency)
			if parseErr != nil {
				return parseErr
			}
			byAccount := make(map[AccountCurrency]string)
			for _, point := range points {
				key := AccountCurrency{Account: point.Account, Currency: point.Currency}
				byAccount[key] = max(byAccount[key], point.Date)
			}
			err = s.saveDailyRefresh(ctx, job, stage, dates, byAccount, navProof(points), func(tx *sql.Tx) (int, error) {
				return len(points), accounts.WriteNAV(ctx, tx, points)
			})
		case "cash":
			periods, parseErr := ParseIBKRCashFlow(report, dates, currency)
			if parseErr != nil {
				return parseErr
			}
			byAccount := make(map[AccountCurrency]string)
			for _, period := range periods {
				byAccount[period.AccountCurrency] = period.Range.To
			}
			if !sameAccounts(stage.Receipts, byAccount) {
				return errFlexScope
			}
			for _, period := range periods {
				if period.Range.From > dates.From {
					return errors.New("资金报表未覆盖增量批次的起始日期")
				}
			}
			err = s.saveDailyRefresh(ctx, job, stage, dates, byAccount, cashProof(periods), func(tx *sql.Tx) (int, error) {
				return accounts.WriteCashFlow(ctx, tx, periods)
			})
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) saveDailyRefresh(ctx context.Context, job *Refresh, stage *RefreshStage, dates calendar.Range, byAccount map[AccountCurrency]string, proof reportProof, write func(*sql.Tx) (int, error)) error {
	if !sameAccounts(stage.Receipts, byAccount) {
		return errFlexScope
	}
	end := dates.To
	for _, date := range byAccount {
		end = min(end, date)
	}
	required := dates.To
	if stage.Kind == "nav" {
		required = ibkrPositionTarget(dates.To, dates.To)
	}
	err := s.commitRefreshBatch(ctx, job, stage, proof, func(tx *sql.Tx, _ *TradeChanges) error {
		count, err := write(tx)
		if err != nil {
			return err
		}
		for scope, date := range byAccount {
			stage.noteReceipt(scope, date)
		}
		stage.Count += count - stage.PartialCount
		stage.Through = max(stage.Through, end)
		if end < required {
			stage.PartialCount = count
		} else {
			stage.PartialCount = 0
			stage.BatchThrough = dates.To
		}
		return nil
	})
	if err != nil {
		return err
	}
	if end < required {
		if stage.Kind == "nav" {
			return errors.New("净值报表尚未覆盖目标日期")
		}
		return errors.New("资金报表尚未覆盖目标日期")
	}
	return nil
}

func (s *Service) saveTradeRefresh(ctx context.Context, job *Refresh, stage *RefreshStage, archive *TradeBackfill, report []byte, dates calendar.Range) error {
	fills, accounts, skipped, err := ParseTradeBackfillBatch(report, dates)
	if err != nil {
		return err
	}
	scopes := make(map[AccountCurrency]string)
	for _, id := range accounts {
		scopes[AccountCurrency{Account: id}] = dates.To
	}
	if !sameAccounts(stage.Receipts, scopes) {
		return errFlexScope
	}
	known := tradeArchiveCoverage(archive)
	if len(known) > 0 && len(known) != len(scopes) {
		return errFlexScope
	}
	for id := range known {
		if _, ok := scopes[AccountCurrency{Account: id}]; !ok {
			return errFlexScope
		}
	}
	batch := TradeBackfillBatch{Range: dates, Status: "done", Accounts: accounts}
	archive.Incremental = appendIncrementalTradeCoverage(archive.Incremental, batch)
	return s.commitRefreshBatch(ctx, job, stage, tradeProof(accounts, dates), func(tx *sql.Tx, changes *TradeChanges) error {
		result := ImportResult{Skipped: skipped}
		if err := applyIncrementalTrades(ctx, tx, archive, dates, accounts, fills, &result, changes); err != nil {
			return err
		}
		stage.Count += len(fills)
		if stage.Result == nil {
			stage.Result = &ImportResult{}
		}
		stage.Result.Imported += result.Imported
		stage.Result.Upgraded += result.Upgraded
		stage.Result.Duplicates += result.Duplicates
		stage.Result.Skipped += result.Skipped
		stage.Result.Pending = append(stage.Result.Pending, result.Pending...)
		stage.Result.Conflicts = append(stage.Result.Conflicts, result.Conflicts...)
		stage.Through, stage.BatchThrough = dates.To, dates.To
		for key, date := range scopes {
			stage.noteReceipt(key, date)
		}
		return nil
	})
}

// Persist the incoming executions, updated coverage and derived closes atomically.
func applyIncrementalTrades(ctx context.Context, tx *sql.Tx, archive *TradeBackfill, dates calendar.Range, accounts []string, fills []Fill, result *ImportResult, changes *TradeChanges) error {
	if err := writeTradeArchive(ctx, tx, archive.ConfigKey, dates, accounts, fills, changes); err != nil {
		return err
	}
	coverage := tradeArchiveCoverage(archive)

	var items []ibkrClosedTrade
	for _, account := range accounts {
		for _, window := range coverage[account] {
			if window.Dates.To < dates.From || window.Dates.From > dates.To {
				continue
			}
			history, err := readArchivedExecutions(ctx, tx, archive.ConfigKey, account, window)
			if err != nil {
				return err
			}
			history = slices.DeleteFunc(history, func(fill Fill) bool {
				// Earlier batches may supply the opening leg of a later close.
				// Recompute through the end of the now contiguous archive.
				return window.afterGap && fill.Source.Position == "O"
			})
			closed, open, pending, err := matchIBKR(history)
			if err != nil {
				return err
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
	if err := writeIBKRImport(ctx, tx, items, result, &dates, changes); err != nil {
		return err
	}
	if err := storeTradeBackfill(ctx, tx, archive); err != nil {
		return err
	}
	return nil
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
