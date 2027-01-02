package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/positions"
	"huikan/internal/query"
)

func TestTradeChain(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "chain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkChainAPI(t, db)
}
func TestMySQLTradeChain(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("chain")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkChainAPI(t, db)
}

func seedChain(t *testing.T, s *service, remaining bool) string {
	t.Helper()
	if err := initializeReview(s.db); err != nil {
		t.Fatal(err)
	}
	fields := ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="SPY" expiry="20261218" strike="550" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
	job := &ingestion.TradeBackfill{ConfigKey: "private-config", Status: "running", Batches: []ingestion.TradeBackfillBatch{
		{Range: calendar.Range{From: "2025-12-29", To: "2025-12-31"}, Status: "pending"},
		{Range: calendar.Range{From: "2026-01-01", To: "2026-03-31"}, Status: "pending"},
	}}
	s.ingest().RunTradeBackfill(job, ingestion.FlexCredentials{}, func(_ context.Context, _ ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		var rows string
		for i, date := range []string{"20251230", "20260318", "20260318", "20260330"} {
			if (i == 0) != (from.Year() == 2025) || i == 3 && remaining {
				continue
			}
			kind, action := "O", "BUY"
			if i >= 2 {
				kind, action = "C", "SELL"
			}
			q := []int{3, 2, 2, 3}[i]
			row := fmt.Sprintf(`<Trade%s tradeID="exec%d" dateTime="%s;%02d0000" buySell="%s" openCloseIndicator="%s" quantity="%d" tradePrice="%d" ibCommission="-%d"/>`, fields, i, date, 10+i, action, kind, q, []int{28, 21, 30, 35}[i], q*6)
			rows += row + row
		}
		return []byte(fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="SYNTH" fromDate="%s" toDate="%s"><Trades>%s</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`, from.Format(time.DateOnly), to.Format(time.DateOnly), rows)), nil
	})
	list, err := s.queries().TradeList(context.Background(), query.ClosingQuery{})
	if err != nil || len(list) == 0 {
		t.Fatal(err, job.Status, job.Error)
	}
	return list[0].ID
}

// Old ledgers can retain the broker close key without the account mapping.
// Each of the first two lots belongs to one close. The third shares only an open.
func seedLegacyChain(t *testing.T, db *sql.DB) {
	t.Helper()
	for i, open := range []string{"2026-02-02", "2026-02-03", "2026-02-02"} {
		lot := trade{ID: fmt.Sprintf("old-%d", i), Asset: "SPY", Market: "美股期权", Side: "short", OptionType: "put",
			Strike: 400, Expiration: "2026-12-18", OpenDate: open, Date: "2026-02-05", Entry: 5, Exit: 1, Quantity: 1, Multiplier: 100, IBKRCloseID: "legacy", IBKROpenID: open}
		if i == 2 {
			lot.IBKRCloseID = "other"
			lot.Date = "2026-02-06"
		}
		if _, err := ledger.Insert(context.Background(), db, lot); err != nil {
			t.Fatal(err)
		}
	}
	// Legacy records may have a reference but no verified opening detail.
	zero := 0.
	if _, err := ledger.Insert(context.Background(), db, trade{ID: "old-zero", Asset: "SPY", Market: "美股期权", Side: "short", OptionType: "put",
		Strike: 400, Expiration: "2026-12-18", Date: "2026-02-10", Exit: 0, Quantity: 1, Multiplier: 100, IBKRCloseID: "no-entry", IBKROpenID: "unverified", IBKRRealized: &zero}); err != nil {
		t.Fatal(err)
	}
}

func checkChainAPI(t *testing.T, db *sql.DB) {
	db.SetMaxOpenConns(1)
	s := &service{db: db}
	id := seedChain(t, s, false)
	u := identity{ID: 1, Admin: true, Available: true}
	call := func(method, path string, status int) ledger.Chain {
		t.Helper()
		r := httptest.NewRequest(method, "/api/trade-chain?"+path, nil)
		r.Header.Set("X-Workspace", u.Scope())
		w := httptest.NewRecorder()
		s.handleAPI(w, r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, u)))
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		var c ledger.Chain
		if status == 200 {
			if err := json.Unmarshal(w.Body.Bytes(), &c); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(w.Body.String(), "private-config") || strings.Contains(w.Body.String(), "exec0") || w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("leaked archive")
			}
		}
		return c
	}
	key := "lotId=" + id + "&event=close"
	call("POST", key, 405)
	call("GET", key+"&account=SYNTH", 400)
	call("GET", key+"&event=open", 400)
	call("GET", "lotId=missing&event=open", 404)
	if c := call("GET", key, 200); c.Status != "partial" || len(c.Events) != 4 {
		t.Fatal(c)
	}
	snap := positions.Snapshot{Account: "SYNTH", Date: "2026-03-31", Positions: map[string]positions.Position{}}
	save := func() {
		if err := s.ingest().SavePositionReport(context.Background(), []positions.Snapshot{snap}, nil); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if c := call("GET", "lotId="+id+"&event=open", 200); c.Status != "closed" || c.Evidence.Basis != "reverse_checked" || *c.Summary.Net != 3840 {
		t.Fatal(c)
	}
	for _, status := range []string{"paused", "running", "completed"} {
		job, err := s.ingest().ReadTradeBackfill(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		job.Status = status
		b, _ := json.Marshal(job)
		if _, err := db.Exec("UPDATE ibkr_trade_backfill SET payload=? WHERE id=1", string(b)); err != nil {
			t.Fatal(err)
		}
		if status != "completed" {
			if c := call("GET", key, 200); c.Status != "partial" || c.Evidence.Reasons[0] != "BACKFILL_ACTIVE" {
				t.Fatal(c)
			}
		}
	}
	if _, err := db.Exec("DELETE FROM trades WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	call("GET", key, 404)
	var other string
	if err := db.QueryRow("SELECT id FROM trades ORDER BY trade_date LIMIT 1").Scan(&other); err != nil {
		t.Fatal(err)
	}
	if c := call("GET", "lotId="+other+"&event=close", 200); c.Status != "partial" || c.Evidence.Reasons[0] != "LEDGER_MISMATCH" {
		t.Fatal(c)
	}
	seedLegacyChain(t, db)
	for _, id := range []string{"old-0", "old-1"} {
		c := call("GET", "lotId="+id+"&event=close", 200)
		if c.Status != "partial" || c.Account != "" || len(c.Evidence.Reasons) == 0 || c.Evidence.Reasons[0] != "MISSING_ACCOUNT" || len(c.Events) != 3 || len(c.Closings) != 1 || len(c.Closings[0].Lots) != 2 || c.Summary.Net == nil || *c.Summary.Net != 800 {
			t.Fatalf("legacy close: %+v", c)
		}
	}

}

func TestChainOpenPosition(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "open.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &service{db: db}
	id := seedChain(t, s, true)
	snap := positions.Snapshot{Account: "SYNTH", Date: "2026-03-30", Positions: map[string]positions.Position{"4321": {Quantity: 3, Multiplier: 100}}}
	if err := s.ingest().SavePositionReport(context.Background(), []positions.Snapshot{snap}, nil); err != nil {
		t.Fatal(err)
	}
	c, err := s.queries().TradeChain(context.Background(), id, false, "2026-03-31", ingestion.ReadChainArchive)
	if err != nil || c.Status != "open" || *c.Summary.Remaining != 3 || c.Evidence.AsOf != snap.Date || c.Evidence.Reasons[0] != "STALE_SNAPSHOT" {
		t.Fatal(c, err)
	}
}

// TestChainBrowser uses the real embedded app, isolated ledger and local candle fixtures.
func TestChainBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	db, err := openDatabase(filepath.Join(t.TempDir(), "chain.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &service{db: db}
	seedChain(t, s, false)
	seedLegacyChain(t, db)
	ctx := context.Background()
	if err := s.ingest().SavePositionReport(ctx, []positions.Snapshot{{Account: "SYNTH", Date: "2026-03-31", Positions: map[string]positions.Position{}}}, nil); err != nil {
		t.Fatal(err)
	}
	for _, stmt := range []string{
		"INSERT INTO trade_ratings SELECT DISTINCT 1,ibkr_close_id,'A' FROM trades WHERE trade_date='2026-03-30'",
		`INSERT INTO trade_tags SELECT DISTINCT 1,ibkr_close_id,'[{"kind":"repeat","name":"按计划"}]' FROM trades WHERE trade_date='2026-03-30'`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range [][3]string{{"put", "2025-12-30", "2026-01-06"}, {"long", "2024-01-04", "2026-03-20"}, {"same", "2026-03-25", "2026-03-25"}} {
		if _, err := ledger.Insert(ctx, db, trade{ID: f[0], Asset: "SPY", Market: "美股期权", OptionType: "put", Side: "long", OpenDate: f[1], Date: f[2], Expiration: "2026-12-18", Strike: 490, Entry: 5, Exit: 6, Quantity: 1, Multiplier: 100}); err != nil {
			t.Fatal(err)
		}
	}
	server := chartBrowserServer(s)
	defer server.Close()
	output, err := exec.Command(node, "chain.browser.cjs", server.URL).CombinedOutput()
	t.Log(string(output))
	if err != nil {
		t.Fatal(err)
	}
}

// A refresh committed between the anchor read and the snapshot read must
// become visible only to the next request.
func TestMySQLChainSnapshotIsolation(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("chain_isolation")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(2)
	s := &service{db: db}
	id := seedChain(t, s, false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	read := func(ctx context.Context, tx *sql.Tx, a ledger.ChainLot, target string) (ledger.ChainArchive, error) {
		snap := positions.Snapshot{Account: "SYNTH", Date: "2026-03-31", Positions: map[string]positions.Position{}}
		if err := s.ingest().SavePositionReport(ctx, []positions.Snapshot{snap}, nil); err != nil {
			return ledger.ChainArchive{}, err
		}
		return ingestion.ReadChainArchive(ctx, tx, a, target)
	}
	c, err := s.queries().TradeChain(ctx, id, false, "2026-03-31", read)
	if err != nil || c.Status != "partial" || c.Evidence.Reasons[0] != "UNKNOWN_BASELINE" {
		t.Fatal(c, err)
	}
	c, err = s.queries().TradeChain(ctx, id, false, "2026-03-31", ingestion.ReadChainArchive)
	if err != nil || c.Status != "closed" {
		t.Fatal(c, err)
	}
}
