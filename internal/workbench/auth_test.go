package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	authpolicy "huikan/internal/identity"
)

func TestIdentityStartup(t *testing.T) {
	d := t.TempDir()
	path := filepath.Join(d, "system.db")
	trades := filepath.Join(d, "trades.db")
	t.Setenv("ADMIN_PASSWORD", "")
	if _, err := openIdentity(path, trades); err == nil {
		t.Fatal("missing password")
	}
	t.Setenv("ADMIN_PASSWORD", "first-secret")
	if _, err := openIdentity(trades, trades); err == nil {
		t.Fatal("shared database")
	}
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			db, err := openIdentity(path, trades)
			if err == nil {
				db.Close()
			}
			done <- err
		}()
	}
	e1, e2 := <-done, <-done
	if e1 != nil && e2 != nil {
		t.Fatal(e1, e2)
	}
	t.Setenv("ADMIN_PASSWORD", "changed-not-used")
	db, err := openIdentity(path, trades)
	if err != nil {
		t.Fatal(err)
	}
	store := authpolicy.Store{DB: db}
	key, err := store.Login("dongyu", "first-secret")
	if err != nil {
		t.Fatal("admin overwritten", err)
	}
	if err = store.Logout(key); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DELETE FROM users"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	if _, err = openIdentity(path, trades); err == nil {
		t.Fatal("missing admin")
	}
	if err = os.WriteFile(path, []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = openIdentity(path, trades); err == nil {
		t.Fatal("corrupt db")
	}
}

func TestInviteOnlyAuth(t *testing.T) {
	t.Setenv("ADMIN_PASSWORD", "first-secret")
	d := t.TempDir()
	db, err := openIdentity(filepath.Join(d, "system.db"), filepath.Join(d, "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	const base = "https://tradeview.work"
	origin, _ := authpolicy.ParseOrigin(base)
	members := newMemberStore(fixtureWorkspace(d))
	defer members.Close()
	a := &authServer{db: db, origin: origin, members: members, next: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) })}
	call := func(path, body, key string) *httptest.ResponseRecorder {
		method := "GET"
		if body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, base+path, strings.NewReader(body))
		r.Header.Set("Origin", base)
		r.Header.Set("X-User", "dongyu")
		r.AddCookie(&http.Cookie{Name: "huikan_session", Value: key})
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		return w
	}
	check := func(path, body, key string, status int) *httptest.ResponseRecorder {
		t.Helper()
		w := call(path, body, key)
		if w.Code != status {
			t.Fatalf("%s got %d want %d", path, w.Code, status)
		}
		return w
	}
	const login = "/api/auth/login"
	const reg = "/api/auth/register"
	const invites = "/api/admin/invites"
	const users = "/api/admin/users"
	check("/api/health", "", "", 200)
	check("/api/trades", "", "", 401)
	check("/api/health/", "", "", 401)
	check("/assets/app.js", "", "", 401)
	first := `{"username":"dongyu","password":"first-secret"}`
	old := check(login, first, "", 204).Result().Cookies()[0]
	if !old.Secure || !old.HttpOnly || old.SameSite != http.SameSiteLaxMode || old.MaxAge != 604800 {
		t.Fatal("cookie flags")
	}
	check("/api/trades", "", old.Value, 403)
	check("/api/research/tasks", "", old.Value, 403)
	check("/api/research/tasks", "", "", 401)
	check(invites, "{}", old.Value, 403)
	check("/api/auth/change-password", `{"password":"second-secret","confirm":"second-secret"}`, old.Value, 204)
	check("/api/me", "", old.Value, 401)
	check(login, first, "", 401)
	admin := check(login, `{"username":"dongyu","password":"second-secret"}`, "", 204).Result().Cookies()[0].Value
	check("/api/trades", "", admin, 202)
	for _, source := range []string{"", "https://elsewhere.invalid"} {
		req := httptest.NewRequest("POST", base+invites, nil)
		req.AddCookie(&http.Cookie{Name: "huikan_session", Value: admin})
		req.Header.Set("Origin", source)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != 403 {
			t.Fatal("CSRF")
		}
	}
	check(users, `{"id":1,"enabled":false}`, admin, 409)
	invite := func() string {
		var data authInput
		json.Unmarshal(check(invites, "{}", admin, 201).Body.Bytes(), &data)
		if data.Invite == "" || strings.Contains(check(invites, "", admin, 200).Body.String(), data.Invite) {
			t.Fatal("invite disclosure")
		}
		return data.Invite
	}
	signup := func(name, code string) string {
		return fmt.Sprintf(`{"username":%q,"invite":%q,"password":"guest-test","confirm":"guest-test","admin":true}`, name, code)
	}
	bad := invite()
	check(invites+"/revoke", `{"id":1}`, admin, 204)
	check(reg, signup("guest", bad), "", 400)
	code := invite()
	check(reg, signup("DONGYU", code), "", 400)
	check(reg, strings.Replace(signup("alice", code), "guest-test", "wrong", 1), "", 400)
	results := make(chan *httptest.ResponseRecorder, 2)
	for _, name := range []string{"alice", "bob"} {
		go func() { results <- call(reg, signup(name, code), "") }()
	}
	x, y := <-results, <-results
	if x.Code == 400 {
		x, y = y, x
	}
	if x.Code != 204 || y.Code != 400 {
		t.Fatal(x.Code, y.Code)
	}
	key := x.Result().Cookies()[0].Value
	var u identity
	json.Unmarshal(check("/api/me", "", key, 200).Body.Bytes(), &u)
	if u.Admin || !u.Available || !u.Demo || u.ID != 2 {
		t.Fatal("unexpected role")
	}
	check("/assets/app.js", "", key, 200)
	check("/api/trades", "", key, 200)
	check("/api/risk", "", key, 200)
	check("/admin", "", key, 403)
	for _, p := range []string{invites, users, "/api/ibkr/refresh", "/api/trades", "/api/review", "/api/research/tasks", "/api/import/ibkr", "/admin", "/api/pmcc/positions/sync"} {
		check(p, "{}", key, 403)
	}
	code = invite()
	check(reg, signup(u.Username, code), "", 400)
	check(reg, signup("newuser", code), "", 204)
	credentials := signup(u.Username, "")
	loginAgain := func() string { return check(login, credentials, "", 204).Result().Cookies()[0].Value }
	other := loginAgain()
	check(users, `{"id":2,"enabled":false}`, admin, 204)
	check(login, credentials, "", 401)
	check(users, `{"id":2,"enabled":true}`, admin, 204)
	check("/api/me", "", other, 401)
	check("/api/me", "", key, 401)
	key = loginAgain()
	check("/api/auth/logout", "{}", key, 204)
	check("/api/me", "", key, 401)
	key = loginAgain()
	db.Exec("UPDATE sessions SET expires=0")
	check("/api/me", "", key, 401)
	for i := 0; i < 12; i++ {
		check(reg, `{"username":"limit"}`, "", 400)
	}
	check(reg, `{"username":"limit"}`, "", 429)
}

func TestAuthBrowser(t *testing.T) { runMemberBrowser(t, "auth.browser.cjs") }
