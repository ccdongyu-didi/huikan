package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"huikan/internal/account"
	"huikan/internal/ledger"
)

// Exercise the embedded page, including the actual NAV adjustments, risk and
// close attribution handlers. No refresh job or broker connection is started.
func TestOverviewBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	t.Setenv("HUIKAN_PMCC", "")
	db, err := openDatabase(filepath.Join(t.TempDir(), "overview.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	profits := []float64{0, 50, 120, 95, 210, 300, 215, 110, 150, 150, -30, -200, -110, 10, 80, 45, 180, 230, 150, 120}
	for _, series := range []struct {
		id        string
		principal float64
		values    []float64
	}{
		{"A", 100000, profits},
		{"B", 1000000, profits},
		{"C", 50000, []float64{0, 510}},
	} {
		for i, value := range series.values {
			date := time.Date(2026, 8, 3+i+i/5*2, 0, 0, 0, 0, time.UTC).Format(time.DateOnly)
			if err := account.InsertNAV(ctx, tx, series.id, date, "USD", series.principal+value, "test"); err != nil {
				t.Fatal(err)
			}
		}
		if err := account.InsertCashFlowPeriod(ctx, tx, series.id, "USD", "2026-08-03", "2026-08-28"); err != nil {
			t.Fatal(err)
		}
	}
	item := trade{ID: "overview-1", Asset: "SPY", Market: "美股期权", OptionType: "call", Side: "long",
		OpenDate: "2026-08-11", Date: "2026-08-14", Expiration: "2026-10-16", Strike: 650,
		Entry: 2, Exit: 10, Quantity: 1, Multiplier: 100, IBKRCloseID: "overview-1", IBKROpenID: "opening-1"}
	if err := ledger.InsertCloseAccount(ctx, tx, item.ID, "A"); err != nil {
		t.Fatal(err)
	}
	if _, err := ledger.Insert(ctx, tx, item); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	server := chartBrowserServer(&service{db: db}, "/api/ibkr/nav", "/api/ibkr/nav/adjusted",
		"/api/ibkr/drawdown/trades", "/api/risk", "/api/risk/budget", "/api/risk/stress", "/api/ibkr/coverage")
	defer server.Close()
	output, err := exec.Command(node, "overview.browser.cjs", server.URL).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(output))
	}
	t.Log(string(output))
}
