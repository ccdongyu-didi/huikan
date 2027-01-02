package workbench

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/query"
)

func TestTradeBackfillCrossYearAndDeduplication(t *testing.T) {
	t.Run("review archive interruption", checkReviewArchiveResume)
	db, err := openDatabase(filepath.Join(t.TempDir(), "backfill.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db2, err := openDatabase(filepath.Join(t.TempDir(), "gap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	checkTradeBackfill(t, db, db2)
}

func checkTradeBackfill(t *testing.T, db, db2 *sql.DB) {
	t.Helper()
	app := &service{db: db}
	ctx := context.Background()
	old := calendar.Range{From: "2025-12-29", To: "2025-12-31"}
	newer := calendar.Range{From: "2026-01-01", To: "2026-01-05"}
	const fields = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20260116" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
	open := `<Trade` + fields + ` tradeID="1" dateTime="20251230;110000" buySell="BUY" openCloseIndicator="O" quantity="3" tradePrice="2" ibCommission="-3"/>`
	closeTrade := `<Trade` + fields + ` tradeID="2" dateTime="20260102;110000" buySell="SELL" openCloseIndicator="C" quantity="-2" tradePrice="3" ibCommission="-1" taxes="-0.2" fifoPnlRealized="196.8"/>`
	report := func(dates calendar.Range, rows string) []byte {
		return []byte(fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" fromDate="%s" toDate="%s"><Trades>%s</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`, dates.From, dates.To, rows))
	}
	for attempt := 0; attempt < 2; attempt++ {
		job := &ingestion.TradeBackfill{ConfigKey: "test", Status: "running", Batches: []ingestion.TradeBackfillBatch{
			{Range: newer, Status: "pending"}, {Range: old, Status: "pending"},
		}}
		app.ingest().RunTradeBackfill(job, ingestion.FlexCredentials{}, func(_ context.Context, _ ingestion.FlexCredentials, from, _ time.Time) ([]byte, error) {
			if from.Format(time.DateOnly) == old.From {
				return report(old, open), nil
			}
			return report(newer, closeTrade), nil
		})
		stored, err := app.ingest().ReadTradeBackfill(ctx)
		if err != nil || stored == nil || stored.Result == nil || stored.Status != "completed" ||
			stored.Result.Imported != 1-attempt || stored.Result.Duplicates != attempt || stored.Result.Realized != 0 {
			t.Fatalf("unexpected checkpoint (attempt %d): %+v, %v", attempt, stored, err)
		}
	}
	review, err := app.queries().QueryClosingLots(ctx, query.ClosingQuery{Limit: -1, From: newer.From, To: newer.To})
	if err != nil || len(review.Trades) != 1 || review.Trades[0].OpenDate != "2025-12-30" ||
		review.Trades[0].Quantity != 2 || math.Abs(review.NetPnL-196.8) > 1e-9 {
		t.Fatalf("cross-year pairing differs: %+v, %v", review, err)
	}
	// Legacy imports can be scoped from the archived execution when the ownership table is empty.
	if _, err := db.Exec("DELETE FROM ibkr_close_accounts"); err != nil {
		t.Fatal(err)
	}
	scope, err := app.readDrawdownTradeScope(ctx, "U123", newer)
	closeID := ledger.CloseKey("U123", "2")
	if err != nil || !scope.Covered || len(scope.Matched) != 1 || scope.Matched[0] != closeID {
		t.Fatalf("archived close did not resolve to the owning account: %+v, %v", scope, err)
	}
	scope, err = app.readDrawdownTradeScope(ctx, "other-account", newer)
	if err != nil || scope.Covered || len(scope.Matched) != 0 || len(scope.Other) != 1 || scope.Other[0] != closeID {
		t.Fatalf("another account's close was included: %+v, %v", scope, err)
	}

	seen := make(map[[2]string]ingestion.Execution)
	fills, skipped, err := ingestion.ParseIBKR(report(calendar.Range{From: old.From, To: newer.To}, open+closeTrade), seen)
	if err != nil {
		t.Fatal(err)
	}
	response := httptest.NewRecorder()
	app.ingest().FinishIBKRImport(response, httptest.NewRequest("POST", "/", nil), fills, seen, ingestion.ImportResult{Skipped: skipped}, nil)
	if response.Code != 200 {
		t.Fatalf("same report did not match full history: %s", response.Body)
	}

	// After a missing middle range, newer closes must remain broker-valued until the gap is repaired.
	app2 := &service{db: db2}
	middle := calendar.Range{From: "2025-12-30", To: "2025-12-31"}
	first := calendar.Range{From: "2025-12-28", To: "2025-12-29"}
	job := &ingestion.TradeBackfill{ConfigKey: "test", Status: "running", Batches: []ingestion.TradeBackfillBatch{
		{Range: newer, Status: "pending"}, {Range: middle, Status: "pending"}, {Range: first, Status: "pending"},
	}}
	app2.ingest().RunTradeBackfill(job, ingestion.FlexCredentials{}, func(_ context.Context, _ ingestion.FlexCredentials, from, _ time.Time) ([]byte, error) {
		switch from.Format(time.DateOnly) {
		case middle.From:
			return nil, errors.New("missing report")
		case first.From:
			return report(first, ""), nil
		default:
			return report(newer, closeTrade), nil
		}
	})
	resumed, err := app2.ingest().ReadTradeBackfill(ctx)
	if err != nil || resumed == nil || resumed.Status != "partial" || resumed.Result == nil || resumed.Result.Realized != 1 {
		t.Fatalf("gap was not handled conservatively: %+v, %v", resumed, err)
	}
	if _, err := db2.Exec("UPDATE trades SET note = '保留我的复盘笔记'"); err != nil {
		t.Fatal(err)
	}
	resumed.Batches[1].Status, resumed.Batches[1].Error = "pending", ""
	app2.ingest().RunTradeBackfill(resumed, ingestion.FlexCredentials{}, func(_ context.Context, _ ingestion.FlexCredentials, from, _ time.Time) ([]byte, error) {
		if from.Format(time.DateOnly) != middle.From {
			t.Fatal("previously saved archive was downloaded again")
		}
		return report(middle, open), nil
	})
	if resumed.Result.Upgraded != 1 || resumed.Status != "completed" {
		t.Fatalf("missing history did not upgrade the close: %+v", resumed)
	}
	var note string
	if err := db2.QueryRow("SELECT note FROM trades").Scan(&note); err != nil || note != "保留我的复盘笔记" {
		t.Fatalf("user note lost during upgrade: %q, %v", note, err)
	}
}
