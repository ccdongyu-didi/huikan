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
	for _, invalid := range []string{`""`, "null", "42", `"bad"`, `"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"`} {
		call("POST", post, base, "", `{"visitor":`+invalid+","+data[1:], 400)
	}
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
	const overview = "/api/admin/usage/overview"
	const visitor = "fedcba9876543210fedcba9876543210"
	withVisitor := `{"visitor":"` + visitor + `",` + strings.Replace(data[1:], id, strings.Repeat("a", 32), 1)
	call("POST", post, base, member, withVisitor, 204)
	raw = call("GET", list, base, admin, "", 200)
	if err := json.Unmarshal([]byte(raw), &report); err != nil || report.Total != 2 || report.VisitorCount != 1 || report.UnidentifiedVisits != 1 || strings.Contains(raw, visitor) {
		t.Fatal(raw, err)
	}
	var linked usage.Visit
	for _, v := range report.Visits {
		if v.VisitorKey != "" {
			linked = v
		}
	}
	if !usage.Key.MatchString(linked.VisitorKey) || linked.VisitorVisits != 1 || linked.VisitorDays != 1 {
		t.Fatal(raw)
	}
	filter := "?visitor=" + linked.VisitorKey + "&feature=overview&source=direct&device=mobile&depth=quick"
	for _, path := range []string{overview, list} {
		call("GET", path+filter, base, "", "", 401)
		call("GET", path+filter, base, member, "", 403)
		call("POST", path+filter, base, admin, "", 405)
		for _, invalid := range []string{"", linked.VisitorKey[:8], linked.VisitorKey + "&visitor=" + id, strings.Repeat("x", 32)} {
			call("GET", path+"?visitor="+invalid, base, admin, "", 400)
		}
		var filtered usage.Report
		body := call("GET", path+filter, base, admin, "", 200)
		if json.Unmarshal([]byte(body), &filtered) != nil || filtered.Total != 1 || filtered.VisitorCount != 1 || filtered.UnidentifiedVisits != 0 ||
			(len(filtered.Visits) == 1) != (path == list) || strings.Contains(body, visitor) {
			t.Fatal(body)
		}
	}
	detail := call("GET", list+"/"+linked.Key, base, admin, "", 200)
	if strings.Contains(detail, visitor) || !strings.Contains(detail, linked.VisitorKey) {
		t.Fatal(detail)
	}
	call("GET", list+"/"+linked.VisitorKey, base, admin, "", 404)
	call("GET", "/guest"+list+filter, base, "", "", 403)
	a.usage.minute = time.Now().Unix() / 60
	a.usage.requests = 600
	call("POST", post, base, "", data, 429)
	call("GET", "/guest/api/trades", base, "", "", 200)
	a.usage = nil
	call("GET", overview+filter, base, admin, "", 503)
	call("POST", post, base, "", data, 503)
	call("GET", list, base, admin, "", 503)
	call("GET", "/guest", base, "", "", 200)
}

func TestGuestAnalytics(t *testing.T) {
	db := memberFixture(t, "http://localhost").db
	checkAnalytics(t, db)
	checkVisitorWrites(t, db)
	checkVisitorReport(t, db)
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
	if _, err = db.Exec("DROP TABLE guest_visit_visitors"); err != nil {
		t.Fatal(err)
	}
	db.Close()
	db, err = s.System()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("INSERT INTO guest_events VALUES('legacy',1,1,1,0,'overview','direct','desktop')"); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec("DROP TABLE guest_visit_visitors"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		db.Close()
		db, err = s.System()
		if err != nil {
			t.Fatal(err)
		}
	}
	defer db.Close()
	var events, links int
	if err = db.QueryRow("SELECT (SELECT COUNT(*) FROM guest_events), (SELECT COUNT(*) FROM guest_visit_visitors)").Scan(&events, &links); err != nil || events != 1 || links != 0 {
		t.Fatal("unexpected upgraded visits", events, links, err)
	}
	analytics, err := s.Analytics()
	if err != nil {
		t.Fatal(err)
	}
	defer analytics.Close()
	if analytics.Stats().MaxOpenConnections != 2 || db.Stats().MaxOpenConnections != 1 {
		t.Fatal("analytics pool")
	}
	checkAnalytics(t, analytics)
	checkVisitorWrites(t, analytics)
	checkVisitorReport(t, analytics)
}

func checkVisitorReport(t *testing.T, db *sql.DB) {
	t.Helper()
	s := usage.Store{DB: db}
	ctx := context.Background()
	tuesday := time.Date(2027, 9, 7, 12, 0, 0, 0, usage.Zone)
	monday := tuesday.AddDate(0, 0, -1)
	const a, b = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	add := func(n int, when time.Time, visitor usage.VisitorID, code string) {
		t.Helper()
		if err := s.Record(ctx, when, usage.Batch{ID: fmt.Sprintf("%032x", n), Visitor: visitor, Source: "direct", Device: "mobile",
			Events: []usage.Event{{Seq: 1, At: when.UnixMilli(), Code: code}}}); err != nil {
			t.Fatal(err)
		}
	}
	list := func(f usage.Filter) usage.Report {
		t.Helper()
		r, err := s.List(ctx, tuesday, f)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	week := usage.Filter{Days: 7}
	if r := list(week); r.Total != 0 || r.VisitorCount != 0 || r.UnidentifiedVisits != 0 {
		t.Fatal(r)
	}
	add(0, monday, "", "calendar")
	if r := list(week); r.Total != 1 || r.VisitorCount != 0 || r.UnidentifiedVisits != 1 {
		t.Fatal(r)
	}
	add(1, monday, a, "trades")
	add(2, monday.Add(time.Hour), a, "spy")
	add(3, tuesday, a, "chain")
	add(4, tuesday.Add(-time.Hour), b, "risk")
	r := list(week)
	if r.Total != 5 || r.VisitorCount != 2 || r.UnidentifiedVisits != 1 || r.Review != [3]int{1, 0, 0} {
		t.Fatal("visit or distinct counts", r)
	}
	first := r.Visits[0]
	if first.VisitorVisits != 3 || first.VisitorDays != 2 || first.VisitorKey == "" || first.VisitorKey == a ||
		r.Visits[1].VisitorVisits != 1 || r.Visits[1].VisitorDays != 1 {
		t.Fatal(r.Visits)
	}
	if r := list(usage.Filter{Days: 1}); r.Total != 2 || r.VisitorCount != 2 || r.Visits[0].VisitorVisits != 1 || r.UnidentifiedVisits != 0 {
		t.Fatal(r)
	}
	if r := list(usage.Filter{Days: 7, Visitor: first.VisitorKey}); r.Total != 3 || r.VisitorCount != 1 || r.UnidentifiedVisits != 0 || r.Features["risk"] != 0 || r.Daily[5].Count != 2 {
		t.Fatal(r)
	}
	if r := list(usage.Filter{Days: 7, Visitor: first.VisitorKey, Feature: "spy"}); r.Total != 1 || r.Visits[0].VisitorDays != 1 {
		t.Fatal(r)
	}
	// Force a display prefix collision across pages without changing the guest random values.
	other := first.VisitorKey[:8] + strings.Repeat("0", 24)
	if _, err := db.Exec("UPDATE guest_visit_visitors SET visitor_key=? WHERE visit_key=?", other, r.Visits[1].Key); err != nil {
		t.Fatal(err)
	}
	for i := 5; i < 25; i++ {
		add(i, tuesday.Add(time.Duration(i)*time.Second), a, "overview")
	}
	r = list(week)
	week.Offset = 20
	second := list(week)
	if r.Visits[0].VisitorVisits != 23 || second.VisitorCount != 2 || second.Visits[0].VisitorVisits != 23 ||
		r.Visits[0].VisitorLabel == second.Visits[1].VisitorLabel || len(r.Visits[0].VisitorLabel) <= 8 {
		t.Fatal("cross-page counts or labels")
	}
}

func checkVisitorWrites(t *testing.T, db *sql.DB) {
	t.Helper()
	s := usage.Store{DB: db}
	ctx := context.Background()
	now := time.Date(2027, 7, 1, 12, 0, 0, 0, usage.Zone)
	b := usage.Batch{ID: strings.Repeat("c", 32), Visitor: "1234567890abcdef1234567890abcdef", Source: "direct", Device: "desktop",
		Events: []usage.Event{{Seq: 2, At: now.UnixMilli(), Code: "risk"}}}
	record := func(batch usage.Batch) {
		t.Helper()
		if err := s.Record(ctx, now, batch); err != nil {
			t.Fatal(err)
		}
	}
	key := func(seq int) string {
		t.Helper()
		var k sql.NullString
		if err := db.QueryRow(`SELECT v.visitor_key FROM guest_events e LEFT JOIN guest_visit_visitors v ON e.visit_key=v.visit_key
			WHERE e.occurred_ms=? AND e.seq=?`, now.UnixMilli(), seq).Scan(&k); err != nil {
			t.Fatal(err)
		}
		return k.String
	}
	errs := make(chan error, 4)
	for i := 0; i < cap(errs); i++ {
		go func() { errs <- s.Record(ctx, now, b) }()
	}
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	first := key(2)
	if !usage.Key.MatchString(first) || first == string(b.Visitor) {
		t.Fatal("missing or raw browser key")
	}
	b.Visitor = "00000000000000000000000000000000"
	b.Events[0].Seq = 1
	record(b)
	if key(1) != first {
		t.Fatal("late batch replaced first association")
	}
	b.ID = strings.Repeat("d", 32)
	b.Events[0].Seq = 3
	b.Visitor = ""
	record(b)
	b.Visitor = "1234567890abcdef1234567890abcdef"
	record(b)
	if key(3) != "" {
		t.Fatal("unidentified visit reassigned")
	}
	if _, err := db.Exec("DELETE FROM guest_visit_visitors WHERE visitor_key IS NULL"); err != nil {
		t.Fatal(err)
	}
	record(b)
	if key(3) != "" {
		t.Fatal("legacy visit attributed")
	}
}

func TestGuestAnalyticsRollback(t *testing.T) {
	db := memberFixture(t, "http://localhost").db
	if _, err := db.Exec(`CREATE TRIGGER fail_event BEFORE INSERT ON guest_events WHEN NEW.seq=2
		BEGIN SELECT RAISE(ABORT,'test rollback'); END`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	b := usage.Batch{ID: strings.Repeat("a", 32), Visitor: "0123456789abcdef0123456789abcdef", Source: "direct", Device: "desktop",
		Events: []usage.Event{{Seq: 1, At: now.UnixMilli(), Code: "overview"}, {Seq: 2, At: now.UnixMilli(), Code: "risk"}}}
	if err := (usage.Store{DB: db}).Record(context.Background(), now, b); err == nil {
		t.Fatal("expected batch failure")
	}
	var n int
	if err := db.QueryRow("SELECT (SELECT COUNT(*) FROM guest_events)+(SELECT COUNT(*) FROM guest_visit_visitors)").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestGuestAnalyticsPurgeRetry(t *testing.T) {
	db := memberFixture(t, "http://localhost").db
	s := usage.Store{DB: db}
	ctx := context.Background()
	now := time.Date(2027, 1, 31, 0, 0, 0, 0, usage.Zone)
	if _, err := db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<1001)
		INSERT INTO guest_visit_visitors(visit_key,expires_ms) SELECT i,? FROM n`, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_delete BEFORE DELETE ON guest_visit_visitors
		BEGIN SELECT RAISE(ABORT,'test purge'); END`); err != nil {
		t.Fatal(err)
	}
	if err := s.Purge(ctx, now); err == nil {
		t.Fatal("expected purge failure")
	}
	if _, err := db.Exec("DROP TRIGGER fail_delete"); err != nil {
		t.Fatal(err)
	}
	if err := s.Purge(ctx, now); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM guest_visit_visitors").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
func checkAnalytics(t *testing.T, db *sql.DB) {
	ctx := context.Background()
	s := usage.Store{DB: db}
	now := time.Date(2026, 12, 31, 23, 59, 50, 0, usage.Zone)
	batch := usage.Batch{ID: strings.Repeat("a", 32), Visitor: "0123456789abcdef0123456789abcdef", Source: "register", Device: "mobile"}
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
	expiry := time.Date(2027, 1, 30, 0, 0, 0, 0, usage.Zone)
	for i, when := range []time.Time{expiry.Add(-time.Millisecond), expiry} {
		if detail, err := s.Detail(ctx, key, when); err != nil || (detail.VisitorKey == "") != (i == 1) {
			t.Fatal("detail ignores link expiry before cleanup", detail, err)
		}
		if err := s.Purge(ctx, when); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM guest_visit_visitors WHERE visit_key=?", key).Scan(&n); err != nil || n != 1-i {
			t.Fatal("link retention", n, err)
		}
		if _, err := s.Detail(ctx, key, when); err != nil {
			t.Fatal("timeline expired early", err)
		}
	}
	if _, err := s.Detail(ctx, key, now.AddDate(0, 0, 89)); err != nil {
		t.Fatal(err)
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
