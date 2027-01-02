package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/query"
)

func TestIBKRRefreshReusesArchivedOpeningAndKeepsIndependentResults(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "refresh.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkRefreshRecovery(t, db)
}

func checkRefreshRecovery(t *testing.T, db *sql.DB) {
	t.Helper()
	t.Setenv("IBKR_FLEX_TOKEN", "42")
	t.Setenv("IBKR_FLEX_QUERY_ID", "1")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "2")
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "USD")
	t.Setenv("IBKR_FLEX_CASH_FLOW_QUERY_ID", "3")
	app := newAdminService(db)
	ctx := context.Background()

	const fields = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20260116" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
	open := `<Trade` + fields + ` tradeID="1" dateTime="20251230;110000" buySell="BUY" openCloseIndicator="O" quantity="2" tradePrice="2" ibCommission="-2"/>`
	closeTrade := `<Trade` + fields + ` tradeID="2" dateTime="20260112;110000" buySell="SELL" openCloseIndicator="C" quantity="-2" tradePrice="3" ibCommission="-1"/>`
	statement := func(from, to, sections string) []byte {
		return []byte(fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="%s" toDate="%s">%s</FlexStatement></FlexStatements></FlexQueryResponse>`, from, to, sections))
	}
	history := ingestion.TradeBackfillBatch{Range: calendar.Range{From: "2025-12-20", To: "2026-01-10"}, Status: "done"}
	fills, accounts, skipped, err := ingestion.ParseTradeBackfillBatch(statement(history.Range.From, history.Range.To, "<Trades>"+open+"</Trades>"), history.Range)
	if err != nil {
		t.Fatal(err)
	}
	history.Accounts, history.Executions, history.Skipped = accounts, len(fills), skipped
	archive := &ingestion.TradeBackfill{Status: "completed", ConfigKey: app.ingest().TradeArchiveKey(ctx), Batches: []ingestion.TradeBackfillBatch{history}}
	if err := app.ingest().SaveTradeBackfillBatch(ctx, archive, &history, fills); err != nil {
		t.Fatal(err)
	}
	fetch := func(_ context.Context, config ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		first, last := from.Format(time.DateOnly), to.Format(time.DateOnly)
		switch config.QueryID {
		case "1":
			if first > "2026-01-06" || first < "2026-01-04" {
				t.Fatalf("wrong trade overlap: %s", first)
			}
			return statement(first, last, "<Trades>"+closeTrade+"</Trades>"), nil
		case "2":
			return statement(first, last, `<EquitySummaryInBase><EquitySummaryByReportDateInBase reportDate="`+last+`" total="1000"/></EquitySummaryInBase>`), nil
		case "3":
			return nil, errors.New("cash report unavailable")
		}
		t.Fatalf("unexpected report configuration: %s", config.QueryID)
		return nil, nil
	}

	for attempt := 0; attempt < 2; attempt++ {
		job := &ingestion.Refresh{Status: "running", Target: "2026-01-12", Stages: []ingestion.RefreshStage{
			{Kind: "trades", Status: "pending"}, {Kind: "nav", Status: "pending"}, {Kind: "cash", Status: "pending"},
		}}
		app.ingest().RunIBKRRefresh(job, fetch)
		saved, err := app.ingest().ReadIBKRRefresh(ctx)
		if err != nil || saved == nil || saved.Status != "partial" || saved.Stages[0].Result == nil ||
			saved.Stages[0].Result.Imported != 1-attempt || saved.Stages[0].Result.Duplicates != attempt ||
			saved.Stages[1].Through != job.Target || saved.Stages[2].Status != "failed" {
			t.Fatalf("unexpected refresh %d: %+v, %v", attempt, saved, err)
		}
	}
	review, err := app.queries().QueryClosingLots(ctx, query.ClosingQuery{Limit: -1, From: "2026-01-12", To: "2026-01-12"})
	if err != nil || len(review.Trades) != 1 || review.Trades[0].OpenDate != "2025-12-30" || review.NetPnL != 197 {
		t.Fatalf("incremental close lost its historical opening: %+v, %v", review, err)
	}
}

func TestRetryKeepsCompletedIBKRStages(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "retry.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := newAdminService(db)
	ctx := context.Background()
	t.Setenv("IBKR_FLEX_TOKEN", "5")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "1")
	t.Setenv("IBKR_FLEX_CASH_FLOW_QUERY_ID", "2")
	previous, err := app.ingest().PlanIBKRRefresh(ctx, "2026-01-12")
	if err != nil {
		t.Fatal(err)
	}
	previous.Status = "partial"
	previous.Stages = previous.Stages[1:3]
	previous.Stages[0].Status, previous.Stages[0].Through, previous.Stages[0].Count = "done", previous.Target, 5
	previous.Stages[1].Status, previous.Stages[1].Error = "failed", "old failure"
	app.ingest().FetchReport = func(_ context.Context, c ingestion.FlexCredentials, _, _ time.Time) ([]byte, error) {
		if c.QueryID != "2" {
			t.Error("retried completed stage")
		}
		return nil, errors.New("new failure")
	}
	if err := app.ingest().SaveIBKRRefresh(ctx, previous); err != nil {
		t.Fatal(err)
	}
	job, err := app.ingest().StartIBKRRefresh(ctx, false, true)
	if err != nil || job.Target != previous.Target || !reflect.DeepEqual(job.Stages[0], previous.Stages[0]) || job.Stages[1].Status != "pending" {
		t.Fatalf("unexpected retry plan: %+v, %v", job, err)
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		running := app.ingest().RefreshRunning()
		if !running {
			result, err := app.ingest().ReadIBKRRefresh(ctx)
			if err != nil || !reflect.DeepEqual(result.Stages[0], previous.Stages[0]) || result.Stages[1].Error == "old failure" {
				t.Fatalf("unexpected retry result: %+v, %v", result, err)
			}
			var events int
			if err := db.QueryRow(`SELECT COUNT(*) FROM ibkr_import_activity WHERE outcome='failed'`).Scan(&events); err != nil || events != 1 {
				t.Fatalf("retry result not retained in activity: %d, %v", events, err)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("retry did not finish")
}
