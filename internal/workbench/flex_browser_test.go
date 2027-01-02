package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	authpolicy "huikan/internal/identity"
	"huikan/internal/ingestion"
)

func TestFlexBrowser(t *testing.T) {
	for _, scenario := range []string{"fresh", "legacy", "missing-key"} {
		t.Run(scenario, func(t *testing.T) { runFlexBrowser(t, scenario, false) })
	}
}

func TestMySQLFlexBrowser(t *testing.T) {
	for _, scenario := range []string{"fresh", "legacy"} {
		t.Run(scenario, func(t *testing.T) { runFlexBrowser(t, scenario, true) })
	}
}

func runFlexBrowser(t *testing.T, scenario string, mysql bool) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("requires Playwright and HUIKAN_AGENT_TEST_NODE")
	}
	testFlexKey(t)
	var auth, db *sql.DB
	var open func(string) (*sql.DB, error)
	var err error
	if mysql {
		store := disposableMySQL(t)
		auth, err = testIdentityDB(store)
		if err != nil {
			t.Fatal(err)
		}
		db, err = store.Workspace("trades")
		open = store.Workspace
	} else {
		t.Setenv("ADMIN_PASSWORD", "temporary-password")
		dir := t.TempDir()
		auth, err = openIdentity(filepath.Join(dir, "auth.db"), filepath.Join(dir, "trades.db"))
		if err != nil {
			t.Fatal(err)
		}
		open = fixtureWorkspace(dir)
		db, err = open("trades")
	}
	defer auth.Close()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	users := authpolicy.Store{DB: auth}
	first, err := users.Login("dongyu", "temporary-password")
	if err != nil {
		t.Fatal(err)
	}
	admin, err := users.Resolve(first)
	if err != nil {
		t.Fatal(err)
	}
	if err := users.ChangePassword(admin, "browser-password"); err != nil {
		t.Fatal(err)
	}
	keys := map[string]string{}
	keys["admin"], err = users.Login("dongyu", "browser-password")
	if err != nil {
		t.Fatal(err)
	}
	if scenario == "fresh" {
		for _, username := range []string{"one", "two"} {
			code, err := users.Invite()
			if err != nil {
				t.Fatal(err)
			}
			keys[username], err = users.Register(username, "browser-password", code)
			if err != nil {
				t.Fatal(err)
			}
		}
	} else {
		t.Setenv("IBKR_FLEX_TOKEN", "71000111")
		t.Setenv("IBKR_FLEX_QUERY_ID", "610001")
		if scenario == "missing-key" {
			t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
		}
		for id, why := range map[string]string{"old-clear": "请先配置此项的 IBKR Flex Token 和 Query ID", "old-unknown": ""} {
			job := ingestion.Refresh{Status: "partial", Target: "2025-09-09", RunRef: ingestion.RunRef{ID: id, Started: "2025-09-10T01:00:00Z", Attempt: 1}, Stages: []ingestion.RefreshStage{{Kind: "trades", Status: "done"}, {Kind: "nav", Status: "done"}, {Kind: "cash", Status: "done"}, {Kind: "positions", Status: "skipped", Error: why}}}
			raw, err := json.Marshal(job)
			if err != nil {
				t.Fatal(err)
			}
			if _, err = db.Exec("INSERT INTO ibkr_sync_attempts VALUES (?,1,'refresh',?,?)", id, job.Started, string(raw)); err != nil {
				t.Fatal(err)
			}
		}
	}
	var failed sync.Map
	fetch := func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		amount := map[string]string{"71000111": "111", "71000222": "222", "71000333": "333", "71000444": "444"}[c.Token]
		if amount == "" {
			t.Error("unexpected credential")
		}
		if c.QueryID == "610002" || c.QueryID == "610012" {
			if _, loaded := failed.LoadOrStore(c.Token, true); !loaded && scenario == "fresh" {
				return flexDocument(flexStatement("C", from.Format(time.DateOnly), to.Format(time.DateOnly), "<Trades/>")), nil
			}
			return flexDocument(flexStatement("C", from.Format(time.DateOnly), to.Format(time.DateOnly), `<AccountInformation currency="USD"/>`+flexNAV(to.Format(time.DateOnly), amount))), nil
		}
		return flexSample(ctx, c, from, to)
	}
	visit := func(phase string, db *sql.DB) {
		t.Helper()
		server := httptest.NewUnstartedServer(nil)
		origin, err := authpolicy.ParseOrigin("http://" + server.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		h, stop, err := newHandler(origin, auth, db, nil, open, fetch)
		if err != nil {
			t.Fatal(err)
		}
		defer stop()
		server.Config.Handler = h
		server.Start()
		defer server.Close()
		cookies, _ := json.Marshal(keys)
		cmd := exec.Command(node, "flex.browser.cjs", server.URL, phase)
		cmd.Env = append(os.Environ(), "TEST_SESSIONS="+string(cookies))
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(phase, err, string(output))
		}
	}
	visit(scenario, db)
	if scenario != "legacy" {
		return
	}
	// Start each phase with a new HTTP server, workspace service, DB pool
	// and browser. Only the identity database and saved workspace persist.
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for _, phase := range []string{"migrated", "disconnected"} {
		t.Setenv("IBKR_FLEX_TOKEN", "")
		t.Setenv("IBKR_FLEX_QUERY_ID", "")
		if phase == "disconnected" {
			t.Setenv("IBKR_FLEX_TOKEN", "71000333")
			t.Setenv("IBKR_FLEX_QUERY_ID", "610002")
		}
		fresh, err := open("trades")
		if err != nil {
			t.Fatal(err)
		}
		visit(phase, fresh)
		if err := fresh.Close(); err != nil {
			t.Fatal(err)
		}
	}
}
