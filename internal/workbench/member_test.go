package workbench

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	assistant "huikan/internal/agent"
	authpolicy "huikan/internal/identity"
)

func memberFixture(t *testing.T, base string) *authServer {
	t.Helper()
	t.Setenv("ADMIN_PASSWORD", "test-secret")
	d := t.TempDir()
	db, err := openIdentity(filepath.Join(d, "system.db"), filepath.Join(d, "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	origin, err := authpolicy.ParseOrigin(base)
	if err != nil {
		t.Fatal(err)
	}
	members := newMemberStore(fixtureWorkspace(d))
	t.Cleanup(members.Close)
	for _, invite := range []string{"invite-one", "invite-two"} {
		hash := sha256.Sum256([]byte(invite))
		if _, err = db.Exec("INSERT INTO invites(digest) VALUES(?)", hash[:]); err != nil {
			t.Fatal(err)
		}
	}
	return &authServer{usage: newUsage(db), db: db, origin: origin, members: members, next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/favicon.ico", "/assets/admin.js", "/assets/usage.js", "/assets/usage.css", "/assets/charts.js":
			serveApp(w, r)
			return
		}
		t.Error("unexpected admin request", r.URL.Path)
		w.WriteHeader(500)
	})}
}

func TestMemberIsolation(t *testing.T) {
	const base = "https://test.invalid"
	a := memberFixture(t, base)
	call := func(key, scope, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Origin", base)
		r.Header.Set("X-Workspace", scope)
		r.Header.Set("X-User", "dongyu")
		r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: key})
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: got %d want %d: %.250s", path, w.Code, status, w.Body.String())
		}
		return w
	}
	signup := func(name string) string {
		body := fmt.Sprintf(`{"username":"%s","password":"password1","confirm":"password1","invite":"invite-%s","admin":true}`, name, name)
		return call("", "", "/api/auth/register", body, 204).Result().Cookies()[0].Value
	}
	one, two := signup("one"), signup("two")
	const chart = "/api/market/candles?symbol=SPY&from=2025-12-18&to=2025-12-18"
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request %s", r.URL.Host)
		return nil, http.ErrNotSupported
	})})
	call("", "", chart, "", 401)
	if !strings.Contains(call(one, "2-true", chart+"&sessions=1", "", 200).Body.String(), "模拟日线") {
		t.Fatal("non-simulated journal")
	}
	t.Run("demo standalone chart", func(t *testing.T) {
		mockDaily(t, "SPY", "Nasdaq", "2025-12-18", 102)
		if !strings.Contains(call(one, "2-true", chart, "", 200).Body.String(), "Nasdaq") {
			t.Fatal("missing public chart")
		}
	})
	const sw = "/api/workspace/switch"
	const trades = "/api/trades"
	const agent = "/api/agent"
	patchNote := func(user, scope string, want int) {
		t.Helper()
		r := httptest.NewRequest("PATCH", base+trades+"/identical", strings.NewReader(`{"note":"个人笔记"}`))
		if want == 204 {
			var rows []ratedTrade
			if err := json.Unmarshal(call(user, scope, trades, "", 200).Body.Bytes(), &rows); err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				if row.ID == "identical" {
					r.Header.Set("X-Trade-Target", row.TradeTarget)
				}
			}
		}
		r.Header.Set("Origin", base)
		r.Header.Set("X-Workspace", scope)
		r.AddCookie(&http.Cookie{Name: a.cookieName(), Value: user})
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("note PATCH: %d, want %d: %s", w.Code, want, w.Body)
		}
	}
	page := call(one, "", "/", "", 200).Body.String()
	if strings.Contains(page, `href="/admin"`) || !strings.Contains(page, `data-workspace="2-true"`) {
		t.Fatal("wrong workspace")
	}
	for _, p := range []string{"/api/ibkr/refresh", "/api/ibkr/nav/sync", "/api/pmcc/positions/sync", "/api/import/ibkr/sync", "/api/admin/users", "/admin", "/api/ibkr/sources", "/api/ibkr/coverage", "/api/ibkr/nav/backfill"} {
		call(one, "", p, "", 403)
	}
	const chain = "/api/trade-chain?event=close&lotId="
	call("", "", chain+"identical", "", 401)
	checkDemo := func() {
		t.Helper()
		var rows []trade
		if json.Unmarshal(call(one, "", trades, "", 200).Body.Bytes(), &rows) != nil || len(rows) != 12 {
			t.Fatal("seed missing or duplicated")
		}
		call(one, "2-true", chain+rows[0].ID, "", 200)
		call(one, "", chain+rows[0].ID, "", 409)
		call(one, "2-false", chain+rows[0].ID, "", 409)
		call(one, "2-true", chain+rows[0].ID, "{}", 403)
		var stress accountStress
		res := call(one, "", "/api/risk/stress?account=DEMO&view=heatmap", "", 200)
		if json.Unmarshal(res.Body.Bytes(), &stress) != nil || stress.Covered != 1 || len(stress.Unknown) != 0 || len(stress.Contracts) != 1 || stress.Contracts[0].ID != "101" || stress.Source != "测试空间模拟收盘价" || len(stress.Columns) == 0 {
			t.Fatalf("demo stress: %s, unknown=%v, covered=%d", stress.Message, stress.Unknown, stress.Covered)
		}
		var out assistant.Reply
		payload := fmt.Sprintf(`{"op":"ask","question":"亏损前三笔","account":"DEMO","today":%q}`, latestCompletedSession())
		if json.Unmarshal(call(one, "", agent, payload, 200).Body.Bytes(), &out) != nil || len(out.Keys) != 3 {
			t.Fatal(out)
		}
		for _, p := range []string{"/api/positions", "/api/ibkr/nav", "/api/risk"} {
			if !strings.Contains(call(one, "", p, "", 200).Body.String(), "DEMO") {
				t.Fatal(p)
			}
		}
	}
	checkDemo()
	patchNote("", "", 401)
	patchNote(one, "2-true", 403)
	call(one, "", trades, "{}", 403)
	call(one, "", "/api/import/ibkr", "{}", 403)
	call(one, "2-true", sw, "{}", 204)
	call(one, "2-true", trades, "{}", 409)
	call(one, "2-true", chart, "", 409)
	call(one, "2-true", "/api/leaps/research", "", 409)
	snapshot := `{"op":"ask","question":"风险概览","account":"PRIVATE","today":"2026-12-22","consent":true}`
	call(one, "2-true", agent, snapshot, 409)
	call(two, "2-true", sw, "{}", 409)
	call(two, "3-true", sw, "{}", 204)
	call(one, "", agent, fmt.Sprintf(`{"op":"ask","question":"请解释亏损前三笔","consent":true,"today":%q}`, latestCompletedSession()), 409)
	call(one, "", agent, `{"op":"save","kind":"规则","body":"private-memory"}`, 200)
	call(one, "", "/api/ibkr/nav/import", `<FlexQueryResponse><FlexStatements><FlexStatement accountId="PRIVATE" baseCurrency="USD"><EquitySummaryInBase><EquitySummaryByReportDateInBase reportDate="20250106" total="12345"/></EquitySummaryInBase></FlexStatement></FlexStatements></FlexQueryResponse>`, 200)
	call(one, "", "/api/ibkr/cash-flow/import", `<FlexQueryResponse><FlexStatements><FlexStatement accountId="PRIVATE" fromDate="20250106" toDate="20250107"><ChangeInNAV currency="USD" depositsWithdrawals="0"/><CashTransactions/></FlexStatement></FlexStatements></FlexQueryResponse>`, 200)
	call(one, "2-false", agent, snapshot, 200)
	call(two, "3-false", agent, snapshot, 422)
	call(two, "", "/api/risk?account=PRIVATE", "", 403)
	for _, user := range []string{one, two} {
		if strings.TrimSpace(call(user, "", trades, "", 200).Body.String()) != "[]" {
			t.Fatal("personal trades not empty")
		}
		for _, p := range []string{"/api/ibkr/nav", agent} {
			body := ""
			if p == agent {
				body = `{"op":"state"}`
			}
			result := call(user, "", p, body, 200).Body.String()
			if strings.Contains(strings.ToLower(result), "private") != (user == one) {
				t.Fatal(p, result)
			}
		}
		asset := "ONE"
		if user == two {
			asset = "TWO"
		}
		call(user, "", trades, fmt.Sprintf(`{"id":"identical","asset":%q,"optionType":"call","side":"long","date":"2025-01-06","expiration":"2025-01-17","strike":100,"entry":1,"exit":2,"quantity":1,"multiplier":100}`, asset), 201)
		call(user, "", "/api/import/ibkr/sync", "{}", 403)
		call(user, "", "/api/admin/invites", "{}", 403)
	}
	const groupDay = groupsPath + "?date=2025-01-06"
	call("", "", groupDay, "", 401)
	call(one, "", groupDay, "", 403)
	call(one, "2-false", groupDay, "{}", 405)
	if w := call(one, "3-false", groupDay, "", 409); w.Header().Get("X-Workspace-Changed") != "1" {
		t.Fatal("missing workspace signal")
	}
	patchNote(one, "2-true", 409)
	patchNote(one, "2-false", 204)
	for user, asset := range map[string]string{one: "ONE", two: "TWO"} {
		scope := map[string]string{one: "2-false", two: "3-false"}[user]
		if got := call(user, scope, groupDay, "", 200).Body.String(); !strings.Contains(got, `"asset":"`+asset+`"`) || strings.Count(got, `"ref":"trade:identical"`) != 1 {
			t.Fatal(got)
		}
		if got := call(user, scope, trades, "", 200).Body.String(); strings.Contains(got, "个人笔记") != (user == one) {
			t.Fatal("review note outside its workspace")
		}
		if got := call(user, scope, chain+"identical", "", 200).Body.String(); !strings.Contains(got, `"asset":"`+asset+`"`) || !strings.Contains(got, "missing_open") {
			t.Fatal(got)
		}
		var answer assistant.Reply
		response := call(user, "", agent, `{"op":"ask","today":"2026-12-22","question":"全部历史 盈利 Top1"}`, 200)
		if json.Unmarshal(response.Body.Bytes(), &answer) != nil || len(answer.Charts) != 1 || answer.Charts[0].Asset != asset || answer.Charts[0].Key != "trade:identical" {
			t.Fatal(answer)
		}
	}
	a.members.Close()
	call(one, "2-false", sw, "{}", 204)
	call(one, "2-true", groupDay, "", 403)
	call(one, "2-false", groupDay, "", 409)
	checkDemo()
	call(one, "2-true", sw, "{}", 204)
	if got := call(one, "", trades, "", 200).Body.String(); !strings.Contains(got, "ONE") || strings.Contains(got, "TWO") {
		t.Fatal(got)
	}
}

func TestMemberBrowser(t *testing.T) {
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	mockSharedAgent(t)
	runMemberBrowser(t, "member.browser.cjs")
}

func TestGuestBrowser(t *testing.T) {
	mockSharedAgent(t)
	runMemberBrowser(t, "guest.browser.cjs")
}

func runMemberBrowser(t *testing.T, script string) {
	t.Helper()
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	srv := httptest.NewUnstartedServer(nil)
	app := memberFixture(t, "http://"+srv.Listener.Addr().String())
	// The overview reads schedule settings in a personal workspace. Expose
	// the same handler as the app without running a background worker.
	app.schedule = &scheduler{server: app, now: time.Now}
	srv.Config.Handler = app
	srv.Start()
	defer srv.Close()
	output, err := exec.Command(node, script, srv.URL).CombinedOutput()
	if err != nil {
		t.Fatal(err, string(output))
	}
}
