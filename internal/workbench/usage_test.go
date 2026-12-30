package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	usage "huikan/internal/guestanalytics"
)

func TestGuestUsageBrowser(t *testing.T) { runMemberBrowser(t, "usage.browser.cjs") }

func TestAdminBrowser(t *testing.T) { runMemberBrowser(t, "admin.browser.cjs") }

func TestGuestUsageAccess(t *testing.T) {
	const base = "http://localhost"
	const post = "/telemetry/guest"
	const list = "/api/admin/usage/visits"
	a := memberFixture(t, base)
	call := func(method, path, origin, cookie, data string, status int) string {
		t.Helper()
		r := httptest.NewRequest(method, base+path, strings.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		r.Header.Set("Cookie", "huikan_session="+cookie)
		r.Header.Set("X-Workspace", "guest")
		if cookie != "" || path != post {
			r.Header.Del("X-Workspace")
		}
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != status || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s %s: %d %s", method, path, w.Code, w.Body)
		}
		return w.Body.String()
	}
	id := "0123456789abcdef0123456789abcdef"
	data := fmt.Sprintf(`{"id":"%s","source":"direct","device":"mobile","events":[{"seq":1,"at":%d,"active":0,"code":"overview"}]}`, id, time.Now().UnixMilli())
	call("POST", post, "", "", "", 403)
	call("POST", post, "https://example.invalid", "", data, 403)
	call("GET", post, base, "", "", 405)
	call("POST", post, base, "", data+"{}", 400)
	call("POST", post, base, "", strings.Replace(data, "overview", "CUSTOM", 1), 400)
	call("POST", post, base, "", strings.Replace(data, `"id"`, `"account":"PRIVATE","id"`, 1), 400)
	call("POST", post, base, "", strings.Repeat(" ", 9000)+data, 400)
	call("GET", list, base, "", "", 401)
	call("GET", list+"/"+id, base, "", "", 401)
	call("POST", "/guest/api/usage", base, "", data, 403)
	identity := a.identities()
	member, err := identity.Register("member", "member-secret", "invite-one")
	if err != nil {
		t.Fatal(err)
	}
	call("GET", list, base, member, "", 403)
	call("GET", list+"/"+id, base, member, "", 403)
	call("POST", post, base, member, data, 204)
	call("POST", post, base, "", data, 204)
	login := func(password string) string {
		k, err := identity.Login("dongyu", password)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	temp := login("test-secret")
	call("GET", list, base, temp, "", 403)
	for _, path := range []string{"/assets/admin.js", "/assets/usage.js", "/assets/usage.css"} {
		call("GET", path, base, "", "", 401)
		call("GET", path, base, member, "", 404)
		call("GET", path, base, temp, "", 403)
		call("GET", "/guest"+path, base, "", "", 404)
	}
	call("GET", "/admin", base, temp, "", 403)
	call("GET", "/admin", base, member, "", 403)
	public := call("GET", "/login", base, "", "", 200)
	if strings.Contains(public, "/assets/admin.js") || strings.Contains(public, "/api/admin/") {
		t.Fatal("login should not include the admin UI")
	}
	u, _ := identity.Resolve(temp)
	if err := identity.ChangePassword(u, "changed-password"); err != nil {
		t.Fatal(err)
	}
	admin := login("changed-password")
	page := call("GET", "/admin", base, admin, "", 200)
	for _, path := range []string{"/assets/admin.js", "/assets/usage.js", "/assets/usage.css", "/assets/charts.js"} {
		if !strings.Contains(page, path) || len(call("GET", path, base, admin, "", 200)) == 0 {
			t.Fatalf("missing admin asset %s", path)
		}
	}
	call("POST", list, base, admin, "", 405)
	call("GET", list+"?days=91", base, admin, "", 400)
	call("GET", list+"/invalid", base, admin, "", 400)
	call("GET", list+"/"+id, base, admin, "", 404)
	var report usage.Report
	raw := call("GET", list, base, admin, "", 200)
	if json.Unmarshal([]byte(raw), &report) != nil || len(report.Visits) != 1 || report.Total != 1 || strings.Contains(raw, id) || strings.Contains(raw, "member") {
		t.Fatal(raw)
	}
	call("GET", list+"/"+report.Visits[0].Key, base, admin, "", 200)
	call("GET", list+"?feature=risk", base, admin, "", 200)
	a.usage.minute = time.Now().Unix() / 60
	a.usage.requests = 600
	call("POST", post, base, "", data, 429)
	call("GET", "/guest/api/trades", base, "", "", 200)
	a.usage = nil
	call("POST", post, base, "", data, 503)
	call("GET", list, base, admin, "", 503)
	call("GET", "/guest", base, "", "", 200)
}

func TestGuestAnalytics(t *testing.T) {
	checkAnalytics(t, memberFixture(t, "http://localhost").db)
}
func TestMySQLGuestAnalytics(t *testing.T) {
	s := disposableMySQL(t)
	db, err := s.System()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TABLE guest_events"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = s.System()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	analytics, err := s.Analytics()
	if err != nil {
		t.Fatal(err)
	}
	defer analytics.Close()
	if analytics.Stats().MaxOpenConnections != 2 || db.Stats().MaxOpenConnections != 1 {
		t.Fatal("analytics pool")
	}
	checkAnalytics(t, analytics)
}
func checkAnalytics(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	s := usage.Store{DB: db}
	now := time.Date(2026, 12, 31, 23, 59, 50, 0, usage.Zone)
	batch := usage.Batch{ID: strings.Repeat("a", 32), Source: "register", Device: "mobile"}
	add := func(when time.Time, seq int, codes ...string) {
		batch.Events = nil
		for i, code := range codes {
			batch.Events = append(batch.Events, usage.Event{Seq: seq + i, Code: code, At: when.UnixMilli() + int64(i), Active: 1000})
		}
		if err := s.Record(ctx, when, batch); err != nil {
			t.Fatal(err)
		}
	}
	list := func(when time.Time, f usage.Filter) usage.Report {
		r, err := s.List(ctx, when, f)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	add(now, 4, "risk", "size", "adjust", "login", "tick")
	add(now, 4, "risk", "size", "adjust", "login", "tick")
	r := list(now, usage.Filter{Days: 1})
	if r.Total != 1 || !r.Visits[0].Gap || r.Visits[0].Actions != 3 || r.Risk != [3]int{1, 1, 1} {
		t.Fatalf("%+v", r)
	}
	key := r.Visits[0].Key
	add(now.Add(-time.Second), 1, "trades", "spy", "chain")
	v, err := s.Detail(ctx, key, now)
	if err != nil || v.Gap || len(v.Events) != 7 || v.Events[0].Code != "trades" || v.Latest != "login" {
		t.Fatal(v, err)
	}
	next := now.Add(time.Minute)
	if err = s.Record(ctx, next, batch); !errors.Is(err, usage.ErrInvalid) {
		t.Fatal("late previous day", err)
	}
	add(next, 1, "overview")
	r = list(next, usage.Filter{Days: 7})
	if r.Total != 2 || r.Deep != 1 || r.Login != 1 || r.Daily[5].Count != 1 || r.Daily[6].Count != 1 || r.Review != [3]int{1, 1, 1} || r.Visits[0].Key == key {
		t.Fatalf("%+v", r)
	}
	if list(next, usage.Filter{Days: 7, Depth: "quick", Feature: "overview", Device: "mobile", Source: "register"}).Total != 1 {
		t.Fatal("filter")
	}
	if list(next, usage.Filter{Days: 1}).Total != 1 {
		t.Fatal("midnight")
	}
	for i := 0; i < 21; i++ {
		batch.ID = fmt.Sprintf("%032x", i)
		add(next, 1, "overview", "spy", "trades", "spy")
	}
	r = list(next, usage.Filter{Days: 30, Offset: 20})
	if r.Total != 23 || len(r.Visits) != 3 || r.Features["spy"] != 22 || r.Review != [3]int{22, 22, 1} {
		t.Fatal("pagination or funnel", r)
	}
	if err := s.Purge(ctx, now.AddDate(0, 0, 90)); err != nil {
		t.Fatal(err)
	}
	var count int
	if db.QueryRow("SELECT COUNT(*) FROM guest_events WHERE visit_key=?", key).Scan(&count) != nil || count != 0 {
		t.Fatal("retention")
	}
	if list(next, usage.Filter{Days: 7}).Total != 22 {
		t.Fatal("removed retained data")
	}
}
