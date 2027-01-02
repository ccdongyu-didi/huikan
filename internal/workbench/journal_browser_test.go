package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"huikan/internal/ledger"
)

// Exercise the embedded page and the real review writes. Only the quote source
// is stubbed in the browser, including gaps and a missing post-close session.
func TestJournalBrowser(t *testing.T) {
	for _, test := range []struct{ name, flag string }{{"groups", "1"}, {"rollback", "0"}} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("HUIKAN_REVIEW_GROUPS", test.flag)
			checkJournalBrowser(t)
		})
	}
}

func checkJournalBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	t.Setenv("HUIKAN_PMCC", "")
	db, err := openDatabase(filepath.Join(t.TempDir(), "journal.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, row := range []struct{ id, symbol, open, close, ref, note string }{
		{"batch-a", "SPY", "2025-12-30", "2026-01-15", "shared", "来源 A"},
		{"batch-b", "SPY", "2026-01-06", "2026-01-15", "shared", "来源 B"},
		{"single", "QQQ", "2026-01-08", "2026-01-08", "", "当日交易"},
		{"older", "MSFT", "2025-12-17", "2025-12-18", "", "十二月交易"},
		{"long", "AAPL", "2024-01-09", "2025-11-18", "", "长持仓"},
	} {
		item := trade{ID: row.id, Asset: row.symbol, Market: "美股期权", OptionType: "call", Side: "long",
			OpenDate: row.open, Date: row.close, Expiration: "2026-04-17", Strike: 605,
			Entry: 1, Exit: 2, Quantity: 1, Multiplier: 100, Fees: 0.50, IBKRCloseID: row.ref, Note: row.note}
		if row.ref != "" {
			item.IBKROpenID = row.id
		}
		if _, err := ledger.Insert(context.Background(), db, item); err != nil {
			t.Fatal(err)
		}
	}
	server := chartBrowserServer(&service{db: db}, groupsPath)
	defer server.Close()
	if output, err := exec.Command(node, "journal.browser.cjs", server.URL).CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
}

func TestStudyBrowser(t *testing.T) {
	runMemberBrowser(t, "study.browser.cjs")
}
