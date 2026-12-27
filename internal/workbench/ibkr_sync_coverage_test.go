package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
)

func TestIBKRCoverageSeparatesScopeAndEvidence(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "coverage.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	s := &service{db: db}
	_, err = db.Exec(`INSERT INTO ibkr_daily_nav VALUES
		('A','2025-09-01','USD',100,'now'),('A','2025-09-10','USD',110,'now'),
		('A','2025-09-06','EUR',90,'now'),('B','2025-09-08','USD',500,'now');
		INSERT INTO ibkr_cash_flow_periods VALUES
		('A','USD','2025-09-01','2025-09-03'),('A','USD','2025-09-06','2025-09-09');
		INSERT INTO pmcc_position_days VALUES ('A','2025-09-09','{"positions":{}}');`)
	if err != nil {
		t.Fatal(err)
	}
	job := &ingestion.TradeBackfill{Status: "completed", ConfigKey: "example", Batches: []ingestion.TradeBackfillBatch{
		{Range: calendar.Range{From: "2025-09-01", To: "2025-09-10"}, Status: "done", Accounts: []string{"A"}},
	}}
	if err := s.ingest().SaveTradeBackfillBatch(ctx, job, nil, nil); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(ingestion.SyncStatus{Range: &calendar.Range{From: "2025-09-01", To: "2025-09-10"}})
	if _, err := db.Exec("INSERT INTO ibkr_sync_status VALUES (1, ?)", string(payload)); err != nil {
		t.Fatal(err)
	}
	report, err := s.ingest().ReadIBKRCoverage(ctx, "2025-09-10", "2025-09-10")
	if err != nil {
		t.Fatal(err)
	}
	lookup := func(kind, account, currency string) ingestion.Coverage {
		t.Helper()
		for _, item := range report.Sources {
			if item.Kind == kind && item.Account == account && item.Currency == currency {
				return item
			}
		}
		t.Fatalf("missing source %s %s %s", kind, account, currency)
		return ingestion.Coverage{}
	}
	if item := lookup("trades", "A", ""); item.Executions == nil || *item.Executions != 0 || item.Through != "2025-09-10" {
		t.Errorf("confirmed zero executions: %+v", item)
	}
	if item := lookup("trades", "B", ""); item.Through != "" || item.Requested == nil {
		t.Errorf("request is not evidence for account B: %+v", item)
	}
	if item := lookup("positions", "A", ""); item.OpenPositions == nil || *item.OpenPositions != 0 || item.Through != "2025-09-09" || item.Target != "2025-09-10" {
		t.Errorf("valid but stale empty holdings: %+v", item)
	}
	if item := lookup("cash", "A", "USD"); !slices.Equal(item.Gaps, []calendar.Range{{From: "2025-09-04", To: "2025-09-05"}, {From: "2025-09-10", To: "2025-09-10"}}) {
		t.Errorf("reconciled periods hide a gap: %+v", item)
	}
	if item := lookup("nav", "A", "EUR"); item.Through != "2025-09-06" {
		t.Errorf("mixed currencies: %+v", item)
	}
	if item := lookup("nav", "B", "USD"); item.Through != "2025-09-08" {
		t.Errorf("mixed accounts: %+v", item)
	}
}

func TestIBKRRefreshHistoryRetriesLatePositionsAndPreservesOtherItems(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "runs.db")
	db, err := openDatabase(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkRefreshHistory(t, db)
}

func checkRefreshHistory(t *testing.T, db *sql.DB) {
	t.Helper()
	t.Setenv("IBKR_FLEX_TOKEN", "123")
	t.Setenv("IBKR_FLEX_QUERY_ID", "1")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "2")
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "USD")
	t.Setenv("IBKR_FLEX_CASH_FLOW_QUERY_ID", "3")
	t.Setenv("IBKR_FLEX_POSITIONS_QUERY_ID", "invalid")
	ctx := context.Background()
	s := &service{db: db}
	s.ingest().RecordIBKRActivity(ctx, "nav-history", "partial", "已有活动")
	legacy := httptest.NewRecorder()
	s.handleAPI(legacy, httptest.NewRequest(http.MethodGet, "/api/ibkr/import-activity", nil))
	var activities []ingestion.ImportActivity
	if err := json.Unmarshal(legacy.Body.Bytes(), &activities); err != nil || len(activities) != 1 || activities[0].Detail != "已有活动" {
		t.Fatalf("legacy import activity lost: %s, %v", legacy.Body.String(), err)
	}
	const target = "2026-01-13"
	const previous = "2026-01-12"
	statement := func(section, from, to string) []byte {
		return []byte(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="A" fromDate="` +
			from + `" toDate="` + to + `">` + section + `</FlexStatement></FlexStatements></FlexQueryResponse>`)
	}
	calls := make(chan string, 20)
	waiting := make(chan struct{})
	release := make(chan struct{})
	positionsAvailable := false
	fetch := func(_ context.Context, config ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		start, end := from.Format(time.DateOnly), to.Format(time.DateOnly)
		calls <- config.QueryID + ":" + end
		switch config.QueryID {
		case "1":
			return statement("<Trades/>", start, end), nil
		case "2":
			return statement(`<EquitySummaryInBase><EquitySummaryByReportDateInBase reportDate="`+previous+`" total="1000"/><EquitySummaryByReportDateInBase reportDate="`+target+`" total="1010"/></EquitySummaryInBase>`, start, end), nil
		case "3":
			return statement(`<ChangeInNAV accountId="A" currency="USD" fromDate="`+start+`" toDate="`+end+`" depositsWithdrawals="0"/><CashTransactions/>`, start, end), nil
		case "4":
			if end == target {
				if !positionsAvailable {
					return nil, ingestion.ErrFlexUnavailable
				}
				close(waiting)
				<-release
			}
			return statement("<OpenPositions/>", start, end), nil
		}
		return nil, errors.New("unexpected query ID")
	}
	job := &ingestion.Refresh{Status: "running", Target: target, Stages: []ingestion.RefreshStage{
		{Kind: "trades", Status: "pending"}, {Kind: "nav", Status: "pending"},
		{Kind: "cash", Status: "pending"}, {Kind: "positions", Status: "pending"},
	}}
	job.Begin()
	if err := s.ingest().SaveIBKRRefresh(ctx, job); err != nil {
		t.Fatal(err)
	}

	// A new service instance resumes the persisted run with the original target.
	s = &service{db: db}
	loadJob := func() *ingestion.Refresh {
		t.Helper()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			running := s.ingest().RefreshRunning()
			if !running {
				saved, err := s.ingest().ReadIBKRRefresh(ctx)
				if err != nil {
					t.Fatal(err)
				}
				return saved
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("refresh did not finish")
		return nil
	}
	if _, err := s.ingest().StartIBKRRefreshSelection(ctx, true, false, "", "", fetch); err != nil {
		t.Fatal(err)
	}
	run := loadJob()
	for _, stage := range run.Stages[:3] {
		if stage.Status != "done" {
			t.Fatalf("independent source did not complete: %+v", stage)
		}
	}
	if run.Status != "partial" || run.Stages[3].Status != "skipped" || len(calls) != 3 {
		t.Fatalf("expected positions to wait for config: %+v", run)
	}
	if _, err := s.ingest().StartIBKRRefreshSelection(ctx, false, true, job.ID, "positions", fetch); !errors.Is(err, ingestion.ErrIBKRRunNoRetry) {
		t.Fatalf("unconfigured report should not be requested: %v", err)
	}

	t.Setenv("IBKR_FLEX_POSITIONS_QUERY_ID", "4")
	if _, err := s.ingest().StartIBKRRefreshSelection(ctx, false, true, job.ID, "positions", fetch); err != nil {
		t.Fatal(err)
	}
	run = loadJob()
	if run.Status != "partial" || run.Stages[3].Through != previous || run.Stages[3].RequestTo != target || len(calls) != 5 {
		t.Fatalf("older snapshot should leave the original target pending: %+v", run)
	}
	before, err := s.loadRisk(httptest.NewRequest(http.MethodGet, "/api/risk?account=A&currency=USD", nil), target)
	if err != nil || before.SnapshotDate != previous || len(before.DataGaps) != 1 || before.DataGaps[0].Kind != "positions" {
		t.Fatalf("risk should point to the pending positions report: %+v, %v", before, err)
	}

	positionsAvailable = true
	if _, err := s.ingest().StartIBKRRefreshSelection(ctx, false, true, job.ID, "positions", fetch); err != nil {
		t.Fatal(err)
	}
	select {
	case <-waiting:
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("positions retry did not reach the report request")
	}
	duplicate, err := s.ingest().StartIBKRRefreshSelection(ctx, false, true, job.ID, "positions", fetch)
	close(release)
	if err != nil || duplicate.Status != "running" || duplicate.Attempt != 3 {
		t.Fatalf("duplicate request should return the existing attempt: %+v, %v", duplicate, err)
	}
	run = loadJob()
	if run.Status != "completed" || run.Attempt != 3 || run.Stages[3].Through != target || len(calls) != 6 {
		t.Fatalf("only positions should be retried: %+v", run)
	}
	if _, err := s.ingest().StartIBKRRefreshSelection(ctx, false, true, job.ID, "positions", fetch); !errors.Is(err, ingestion.ErrIBKRRunNoRetry) {
		t.Fatalf("duplicate retry after completion: %v", err)
	}
	after, err := s.loadRisk(httptest.NewRequest(http.MethodGet, "/api/risk?account=A&currency=USD", nil), target)
	if err != nil || after.SnapshotDate != target || len(after.DataGaps) != 0 || len(after.Adjusted) != 2 {
		t.Fatalf("risk should reflect the recovered account coverage: %+v, %v", after, err)
	}

	result := httptest.NewRecorder()
	s.handleAPI(result, httptest.NewRequest(http.MethodGet, "/api/ibkr/runs", nil))
	var history []struct {
		Attempt int
		Result  ingestion.Refresh
	}
	if err := json.Unmarshal(result.Body.Bytes(), &history); result.Code != http.StatusOK || err != nil ||
		len(history) != 3 || history[0].Result.Stages[3].Status != "done" ||
		history[1].Result.Stages[3].Error == "" || history[2].Result.Stages[3].Status != "skipped" {
		t.Fatalf("run history lost earlier attempts: %s, %v", result.Body.String(), err)
	}
}

func TestInterruptedRuns(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "recovery.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkInterruptedRuns(t, db)
}

func checkInterruptedRuns(t *testing.T, db *sql.DB) {
	t.Helper()
	for _, kind := range []string{"xml", "refresh", "nav-history", "trade-history"} {
		if _, err := db.Exec(`INSERT INTO ibkr_sync_attempts VALUES (?,1,?,'2026-01-02',?)`, kind, kind, `{"status":"running"}`); err != nil {
			t.Fatal(err)
		}
	}
	svc := ingestion.New(db)
	for i := 0; i < 2; i++ {
		if err := svc.CloseInterruptedIBKRDirectRuns(); err != nil {
			t.Fatal(err)
		}
	}
	for _, kind := range []string{"xml", "refresh", "nav-history", "trade-history"} {
		var raw string
		if err := db.QueryRow("SELECT payload FROM ibkr_sync_attempts WHERE run_id=?", kind).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var result struct{ Status string }
		if err := json.Unmarshal([]byte(raw), &result); err != nil {
			t.Fatal(err)
		}
		want := "running"
		if kind == "xml" {
			want = "paused"
		}
		if result.Status != want {
			t.Fatalf("%s: got %s, want %s", kind, result.Status, want)
		}
	}
}
