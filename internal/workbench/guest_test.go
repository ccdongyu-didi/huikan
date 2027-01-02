package workbench

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGuestIsolation(t *testing.T) {
	const base = "https://test.invalid"
	a := memberFixture(t, base)
	t.Setenv("HUIKAN_PMCC", "1")
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected guest market request to %s", r.URL.Host)
		return nil, errors.New("offline")
	})})
	call := func(method, path, key, scope, body string, want int) string {
		t.Helper()
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Origin", base)
		r.Header.Set("X-Workspace", scope)
		r.Header.Set("X-User", "dongyu")
		if key != "" {
			r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: key})
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want || len(w.Result().Cookies()) != 0 {
			t.Fatalf("%s %s: got %d want %d: %.200s", method, path, w.Code, want, w.Body.String())
		}
		return w.Body.String()
	}
	for _, path := range []string{"/login", "/register"} {
		if !strings.Contains(call("GET", path, "", "", "", 200), `href="/guest"`) {
			t.Fatal("missing guest link", path)
		}
	}
	page := call("GET", "/guest", "", "", "", 200)
	if !strings.Contains(page, `data-workspace="guest"`) || !strings.Contains(page, "游客模式 · 模拟数据") {
		t.Fatal("missing guest workspace")
	}
	for _, denied := range []string{`href="/admin"`, `id="switch-space"`, `data-view="import"`, `data-view="pmcc"`, "data-logout"} {
		if strings.Contains(page, denied) {
			t.Fatal("unexpected guest control", denied)
		}
	}
	for _, needed := range []string{`id="ag-open"`, `/guest/assets/agent.js`, `/guest/assets/markdown-it.min.js`} {
		if !strings.Contains(page, needed) {
			t.Fatal("missing guest agent", needed)
		}
	}
	call("GET", "/guest/assets/agent.js", "", "", "", 200)
	call("GET", "/guest/assets/markdown-it.min.js", "", "", "", 200)
	call("GET", "/guest/assets/app.js", "", "", "", 200)
	call("GET", "/guest/assets/pmcc.js", "", "", "", 404)
	for _, method := range []string{"GET", "PUT", "PATCH"} {
		call(method, "/guest"+groupsPath, "", "guest", "", 403)
		call(method, groupsPath, "", "guest", "", 401)
	}
	call("GET", "/api/trades", "", "guest", "", 401)
	call("GET", "/api/me", "", "guest", "", 401)
	call("GET", "/guest/api/trades", "", "1-false", "", 409)
	call("GET", "/guest/api/positions?account=PRIVATE", "", "guest", "", 403)
	call("GET", "/guest/api/risk?account=PRIVATE", "", "guest", "", 403)
	for _, path := range []string{"/admin", "/api/admin/users", "/api/agent", "/api/workspace/switch", "/api/ibkr/refresh", "/api/import/ibkr/history", "/api/market/spy", "/api/pmcc"} {
		call("GET", "/guest"+path, "", "guest", "", 403)
	}
	for _, path := range []string{"/api/trades", "/api/risk/budget?account=DEMO&currency=USD", "/api/workspace/switch", "/api/ibkr/nav/import", "/api/import/ibkr", "/api/leaps/research", "/api/auth/logout", "/api/admin/invites"} {
		call("POST", "/guest"+path, "", "guest", `{"floor":"0"}`, 403)
	}
	for _, method := range []string{"PATCH", "PUT", "DELETE"} {
		call(method, "/guest/api/trades/sample-01", "", "guest", "{}", 403)
	}
	for path, token := range map[string]string{
		"me": `"guest":true`, "positions": "DEMO", "ibkr/nav": "DEMO", "risk": "DEMO",
		"risk/stress?account=DEMO&view=heatmap":   "测试空间模拟收盘价",
		"trade-chain?event=close&lotId=sample-01": "sample-01",
		"market/candles?symbol=SPY":               "模拟日线",
		"leaps/research":                          "内置 SPY 日线",
	} {
		if !strings.Contains(call("GET", "/guest/api/"+path, "", "guest", "", 200), token) {
			t.Error(path, "missing", token)
		}
	}
	for _, table := range []string{"sessions", "workspaces", "users WHERE admin=0", "invites WHERE used_by IS NOT NULL"} {
		var count int
		if err := a.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatal("unexpected identity write", table, count, err)
		}
	}

	// Same guest URL and sample IDs, even in a browser with a real session.
	key, err := a.identities().Register("one", "password1", "invite-one")
	if err != nil {
		t.Fatal(err)
	}
	const budget = "/api/risk/budget?account=DEMO&currency=USD"
	call("POST", budget, key, "2-true", `{"floor":"123"}`, 204)
	if !strings.Contains(call("GET", "/guest"+budget, key, "guest", "", 200), `"floor":5000000`) {
		t.Fatal("guest read member budget")
	}
	call("POST", "/guest/api/workspace/switch", key, "guest", "{}", 403)
	call("POST", "/api/workspace/switch", key, "2-true", "{}", 204)
	call("GET", "/api/trades", key, "guest", "", 409)
	const private = `{"id":"sample-01","asset":"PRIVATE","optionType":"call","side":"long","date":"2025-01-06","expiration":"2025-01-17","strike":100,"entry":1,"exit":2,"quantity":1,"multiplier":100}`
	call("POST", "/api/trades", key, "2-false", private, 201)
	for _, cookie := range []string{"", key} {
		var trades []trade
		body := call("GET", "/guest/api/trades", cookie, "", "", 200)
		if json.Unmarshal([]byte(body), &trades) != nil || len(trades) != 12 || strings.Contains(body, "PRIVATE") {
			t.Fatal("wrong guest ledger")
		}
	}
	if !strings.Contains(call("GET", "/api/trades", key, "2-false", "", 200), "PRIVATE") {
		t.Fatal("member session changed")
	}
}

func TestLegacyDemoNotes(t *testing.T) {
	store := newMemberStore(fixtureWorkspace(t.TempDir()))
	defer store.Close()
	demo, err := store.OpenGuest()
	if err != nil {
		t.Fatal(err)
	}
	list := func(s *service) map[string]ratedTrade {
		t.Helper()
		w := httptest.NewRecorder()
		s.listTrades(w, httptest.NewRequest("GET", "/api/trades", nil))
		var rows []ratedTrade
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil || len(rows) != 12 {
			t.Fatal("expected twelve sample trades", w.Code, len(rows))
		}
		out := make(map[string]ratedTrade)
		for _, row := range rows {
			out[row.ID] = row
		}
		return out
	}
	fresh := list(demo)
	const old = "模拟交易 · 仅供练习"
	if _, err := demo.db.Exec("UPDATE trades SET note=?", old); err != nil {
		t.Fatal(err)
	}
	for id, row := range list(demo) {
		if row.Note != old || row.ReviewNote == nil || *row.ReviewNote == "" || *row.ReviewNote != fresh[id].Note {
			t.Fatal("sample note mismatch", id)
		}
	}
	// Even the same identifiers and text in a personal ledger must stay untouched.
	for id, row := range list(&service{db: demo.db, member: true}) {
		if row.Note != old || row.ReviewNote != nil {
			t.Fatal("personal record changed", id)
		}
	}
	if _, err := demo.db.Exec("UPDATE trades SET note='保留' WHERE id='sample-01'"); err != nil {
		t.Fatal(err)
	}
	if _, err := demo.db.Exec("INSERT INTO closing_notes(ref_id,review_note) VALUES('sample-02','')"); err != nil {
		t.Fatal(err)
	}
	got := list(demo)
	if got["sample-01"].Note != "保留" || got["sample-01"].ReviewNote != nil ||
		got["sample-02"].ReviewNote == nil || *got["sample-02"].ReviewNote != "" {
		t.Fatal("existing note or deliberate clearing lost")
	}
}

func TestGuestRefresh(t *testing.T) {
	checkGuestRefresh(t, fixtureWorkspace(t.TempDir()), "SELECT RAISE(ABORT,'forced failure')")
}

func TestMySQLGuestRefresh(t *testing.T) {
	checkGuestRefresh(t, disposableMySQL(t).Workspace, "SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='forced failure'")
}

func checkGuestRefresh(t *testing.T, connect func(string) (*sql.DB, error), failure string) {
	t.Helper()
	store := newMemberStore(func(name string) (*sql.DB, error) {
		if name != "guest" {
			t.Fatal("wrong guest database", name)
		}
		return connect(name)
	})
	defer store.Close()
	open := func() *service {
		t.Helper()
		s, err := store.OpenGuest()
		if err != nil || !s.demo || !s.member {
			t.Fatal("open guest", err)
		}
		return s
	}
	s := open()
	if open() != s {
		t.Fatal("guest service not shared")
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	// Stand in for yesterday's sample and interrupt regeneration at its last step.
	exec("UPDATE demo_seed SET version=2")
	exec("UPDATE trades SET note='previous'")
	exec("CREATE TRIGGER fail_guest BEFORE INSERT ON pmcc_position_days FOR EACH ROW BEGIN " + failure + "; END")
	store.Close()
	if _, err := store.OpenGuest(); err == nil || !strings.Contains(err.Error(), "forced failure") {
		t.Fatal("expected failure", err)
	}
	db, err := connect("guest")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM trades WHERE note='previous'").Scan(&count); err != nil || count != 12 {
		t.Fatal("guest rollback", count, err)
	}
	if _, err := db.Exec("DROP TRIGGER fail_guest"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s = open()
		for table, want := range map[string]int{"demo_seed": 1, "trades": 12, "trades WHERE note='previous'": 0, "ibkr_daily_nav": 24, "ibkr_cash_flow_periods": 1, "ibkr_close_accounts": 12, "pmcc_position_days": 1, "risk_budgets": 1} {
			if err := s.db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != want {
				t.Fatalf("%s got %d want %d: %v", table, count, want, err)
			}
		}
		store.Close()
	}
}
