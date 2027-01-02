package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
)

func reviewFill(t *testing.T, id, date, clock, action, position, quantity string) ingestion.Fill {
	t.Helper()
	f, err := ingestion.ParseIBKRFill(ingestion.Execution{Account: "A", Contract: "42", ID: id, DateTime: clock, TradeDate: date,
		Strike: "500", Right: "C", Expiry: "20260417", Multiplier: "100", Underlying: "SPY", Price: "2", Action: action, Position: position,
		Quantity: quantity, Commission: "0", Category: "OPT", Currency: "USD", Level: "EXECUTION"})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func saveReviewArchive(s *service, config string, fills ...ingestion.Fill) error {
	batch := ingestion.TradeBackfillBatch{Range: calendar.Range{From: "2026-03-03", To: "2026-03-04"}, Accounts: []string{"A"}, Status: "done"}
	job := ingestion.TradeBackfill{ConfigKey: config, Status: "completed", Batches: []ingestion.TradeBackfillBatch{batch}}
	return s.ingest().SaveTradeBackfillBatch(context.Background(), &job, &batch, fills)
}

func TestReviewDateEvidence(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "dates.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkReviewDateEvidence(t, db)
}
func TestMySQLReviewDateEvidence(t *testing.T) {
	store := disposableMySQL(t)
	db, err := store.Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkReviewDateEvidence(t, db)
}
func checkReviewDateEvidence(t *testing.T, db *sql.DB) {
	t.Helper()
	if err := initializeReview(db); err != nil {
		t.Fatal(err)
	}
	s := &service{db: db}
	ctx := context.Background()
	explicit := reviewFill(t, "explicit", "20260304", "20260304;110000", "SELL", "C", "1")
	fallback := reviewFill(t, "fallback", "", "20260304;110001", "SELL", "C", "1")
	changed := reviewFill(t, "changed", "20260303", "20260304;110002", "SELL", "C", "1")
	rows := make(map[string]*ledger.ReviewClosing)
	for _, id := range []string{"explicit", "fallback", "changed", "xml", "unmapped"} {
		item := explicit.Item
		item.ID = id
		item.IBKRCloseID = ledger.CloseKey("A", id)
		account := "A"
		if id == "unmapped" {
			account = ""
		}
		ledger.AppendReviewLot(rows, item, account)
	}
	ledger.AppendReviewLot(rows, ledger.Trade{ID: "manual"}, "")
	read := func() (map[string]ingestion.ReviewDate, error) {
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		return ingestion.ReviewDates(ctx, tx, rows)
	}
	ref := func(id string) string { return "close:" + ledger.CloseKey("A", id) }
	if err := saveReviewArchive(s, "other-key", explicit); err != nil {
		t.Fatal(err)
	}
	if err := saveReviewArchive(s, "private-key", explicit, fallback, changed); err != nil {
		t.Fatal(err)
	}
	checkRowCount(t, db, "ibkr_trade_execution_refs", 4)
	if err := saveReviewArchive(s, "private-key", explicit, explicit); err == nil {
		t.Fatal("duplicate archive execution accepted")
	}
	assert := func() {
		evidence, err := read()
		if err != nil {
			t.Fatal(err)
		}
		for id, want := range map[string]string{"explicit": "broker_verified", "fallback": "report_fallback", "changed": "conflict", "xml": "ledger_only", "unmapped": "unmapped"} {
			if d := evidence[ref(id)]; d.Source != want {
				t.Fatalf("%s: %+v", id, d)
			}
		}
		if evidence["trade:manual"].Source != "manual" || evidence[ref("changed")].ArchiveDate != "2026-03-03" {
			t.Fatal(evidence)
		}
		b, _ := json.Marshal(evidence)
		if strings.Contains(string(b), "private-key") || strings.Contains(string(b), "Commission") {
			t.Fatal(string(b))
		}
	}
	assert()
	if err := saveReviewArchive(s, "private-key", changed); err != nil {
		t.Fatal(err)
	}
	checkRowCount(t, db, "ibkr_trade_execution_refs", 2)
	got, err := read()
	if err != nil || got[ref("explicit")].Source != "ledger_only" {
		t.Fatal(got, err)
	}
	if err := saveReviewArchive(s, "private-key", explicit, fallback, changed); err != nil {
		t.Fatal(err)
	}
	assert()
	wrong := explicit.Source
	wrong.Account = "B"
	raw, _ := json.Marshal(wrong)
	if _, err := db.Exec("UPDATE ibkr_trade_executions SET payload=? WHERE config_key='private-key' AND trade_id='explicit'", string(raw)); err != nil {
		t.Fatal(err)
	}
	if got, err := read(); err != nil || got[ref("explicit")].Source != "conflict" {
		t.Fatal(got, err)
	}
	if _, err := db.Exec("DROP TABLE ibkr_trade_execution_refs"); err != nil {
		t.Fatal(err)
	}
	if _, err := read(); err == nil {
		t.Fatal("lookup failure became missing archive")
	}
}
