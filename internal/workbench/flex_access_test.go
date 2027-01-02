package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"huikan/internal/ingestion"
)

const flexOrigin = "https://workbench.test"

type flexClient struct {
	server     *authServer
	key, scope string
}

func (c flexClient) send(method, path, rev, body string, override ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, flexOrigin+path, strings.NewReader(body))
	r.Header.Set("Origin", flexOrigin)
	r.Header.Set("X-User", "dongyu")
	r.Header.Set("X-IBKR-Import", "1")
	r.Header.Set("X-Workspace", c.scope)
	if rev != "" {
		r.Header.Set("X-Flex-Revision", rev)
	}
	for i := 0; i < len(override); i += 2 {
		r.Header.Set(override[i], override[i+1])
	}
	r.AddCookie(&http.Cookie{Name: c.server.cookieName(), Value: c.key})
	w := httptest.NewRecorder()
	c.server.ServeHTTP(w, r)
	return w
}
func (c flexClient) check(t *testing.T, expected int, method, path, rev, body string, override ...string) string {
	t.Helper()
	w := c.send(method, path, rev, body, override...)
	if w.Code != expected {
		t.Fatalf("%s %s returned %d, want %d: %.180s", method, path, w.Code, expected, w.Body.String())
	}
	return w.Body.String()
}
func (c flexClient) current(t *testing.T) identity {
	t.Helper()
	u, err := c.server.identities().Resolve(c.key)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
func (c flexClient) switchSpace(t *testing.T) flexClient {
	t.Helper()
	c.check(t, 204, "POST", "/api/workspace/switch", "", "{}")
	c.scope = c.current(t).Scope()
	return c
}
func registerFlexClient(t *testing.T, a *authServer, name string) flexClient {
	t.Helper()
	key, err := a.identities().Register(name, "password-one", "invite-"+name)
	if err != nil {
		t.Fatal(err)
	}
	client := flexClient{server: a, key: key}
	client.scope = client.current(t).Scope()
	return client
}
func loginFlexAdmin(t *testing.T, a *authServer) flexClient {
	t.Helper()
	store := a.identities()
	key, err := store.Login("dongyu", "test-secret")
	if err != nil {
		t.Fatal(err)
	}
	c := flexClient{a, key, "1-false"}
	c.check(t, 403, "GET", flexConfigPath, "", "")
	c.check(t, 403, "PUT", flexConfigPath, "0", flexAll)
	if err = store.ChangePassword(c.current(t), "changed-password"); err != nil {
		t.Fatal(err)
	}
	c.key, err = store.Login("dongyu", "changed-password")
	if err != nil {
		t.Fatal(err)
	}
	return c
}
func flexServer(t *testing.T, fetch ingestion.FlexReportFetcher) *authServer {
	t.Helper()
	base := memberFixture(t, flexOrigin)
	h, stop, err := newHandler(base.origin, base.db, flexDB(t), nil, fixtureWorkspace(t.TempDir()), fetch)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	return h.(*authServer)
}

func TestFlexAccess(t *testing.T) {
	keyFile := testFlexKey(t)
	t.Setenv("IBKR_FLEX_TOKEN", "77773333")
	t.Setenv("IBKR_FLEX_QUERY_ID", "55551111")
	a := flexServer(t, func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		t.Error("unexpected broker request")
		return nil, errors.New("offline")
	})
	anon := flexClient{server: a}
	anon.check(t, 401, "GET", flexConfigPath, "", "")
	anon.check(t, 401, "PUT", flexConfigPath, "", "{}")
	admin := loginFlexAdmin(t, a)
	member := registerFlexClient(t, a, "one")
	for _, path := range []string{flexConfigPath, refreshPath, navSyncPath, positionSyncPath, tradeSyncPath, cashSyncPath, "/api/ibkr/coverage", "/api/ibkr/sources"} {
		member.check(t, 403, "GET", path, "", "")
		member.check(t, 403, "POST", path, "", "")
		admin.check(t, 403, "GET", "/guest"+path, "", "", "X-Workspace", "guest")
	}
	for _, c := range []flexClient{admin, member.switchSpace(t)} {
		status := c.check(t, 200, "GET", flexConfigPath, "", "")
		if !strings.Contains(status, `"revision":"0"`) || strings.Contains(status, "legacy") != (c == admin) {
			t.Fatal(status)
		}
		for _, path := range []string{"/api/ibkr/coverage", "/api/ibkr/sources", refreshPath, "/api/ibkr/runs"} {
			c.check(t, 200, "GET", path, "", "")
		}
		c.check(t, 403, "PUT", flexConfigPath, "", flexAll, "Origin", "https://evil.invalid")
		c.check(t, 409, "PUT", flexConfigPath, "", flexAll, "X-Workspace", "3-false")
		c.check(t, 403, "PUT", flexConfigPath, "", flexAll, "X-Workspace", "")
		c.check(t, 400, "PUT", flexConfigPath, "", flexAll)
		c.check(t, 400, "PUT", flexConfigPath+"?user=1", "0", flexAll)
		c.check(t, 400, "PUT", flexConfigPath, "0", `{"token":"1","navQueryId":"2","database":"trades"}`)
		c.check(t, 400, "DELETE", flexConfigPath, "", "")
		c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
		c.check(t, 409, "DELETE", flexConfigPath, "0", "")
		c.check(t, 409, "PUT", flexConfigPath, "0", flexAll)
		c.check(t, 400, "POST", refreshPath+"?run=missing", "", "")
		c.check(t, 400, "POST", refreshPath+"?retry=failed&source=trades", "", "")
		c.check(t, 400, "POST", refreshPath, "", `{"user":"1"}`)
		c.check(t, 400, "POST", navSyncPath+"?account=other", "", flexDay)
		for _, path := range []string{navSyncPath, positionSyncPath, tradeSyncPath, cashSyncPath, refreshPath} {
			c.check(t, 403, "POST", path, "", "", "X-Workspace", "")
			c.check(t, 400, "POST", path, "", "", "X-IBKR-Import", "")
			c.check(t, 409, "POST", path, "", "", "X-Workspace", "3-false")
		}
		t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
		if !strings.Contains(c.check(t, 200, "GET", flexConfigPath, "", ""), "unavailable") {
			t.Fatal("missing key")
		}
		c.check(t, 503, "PUT", flexConfigPath, "1", flexAll)
		c.check(t, 503, "POST", navSyncPath, "", flexDay)
		c.check(t, 200, "GET", "/api/ibkr/nav", "", "")
		if c != admin {
			xml := flexDocument(flexStatement("X", "2025-09-09", "2025-09-09", `<AccountInformation currency="EUR"/>`+flexNAV("2025-09-09", "1")))
			c.check(t, 200, "POST", "/api/ibkr/nav/import", "", string(xml))
			for _, path := range []string{flexConfigPath + "/migrate", "/api/ibkr/nav/backfill", "/api/import/ibkr/backfill", "/api/admin/users"} {
				c.check(t, 403, "GET", path, "", "")
				c.check(t, 403, "POST", path, "0", "")
			}
			c.check(t, 403, "PATCH", flexConfigPath, "1", "")
			member = c
		} else {
			c.check(t, 405, "POST", flexConfigPath, "1", "")
			c.check(t, 400, "POST", flexConfigPath+"/migrate", "", "")
			c.check(t, 409, "POST", flexConfigPath+"/migrate", "0", "")
		}
		c.check(t, 204, "DELETE", flexConfigPath, "1", "")
		t.Setenv("HUIKAN_FLEX_KEY_FILE", keyFile)
		if !strings.Contains(c.check(t, 200, "GET", flexConfigPath, "", ""), "disconnected") {
			t.Fatal("reconnected after deletion")
		}
	}
	member.switchSpace(t)
	member.check(t, 409, "PUT", flexConfigPath, "2", flexAll)
	if _, err := a.db.Exec("UPDATE users SET enabled=0 WHERE id=2"); err != nil {
		t.Fatal(err)
	}
	member.check(t, 401, "GET", flexConfigPath, "", "")
	if strings.Contains(admin.check(t, 200, "GET", "/api/admin/users", "", ""), "flex") {
		t.Fatal("admin sees member config")
	}
}

func TestFlexConcurrentUsers(t *testing.T) {
	testFlexKey(t)
	entered := make(chan string, 3)
	release := make(chan struct{})
	blocked := true
	defer func() {
		if blocked {
			close(release)
		}
	}()
	a := flexServer(t, func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		if c.QueryID != "610002" {
			return nil, errors.New("unexpected query")
		}
		select {
		case <-release:
		default:
			entered <- c.Token
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		amount := map[string]string{"73001111": "101", "73002222": "202", "73003333": "303"}[c.Token]
		return flexDocument(flexStatement("SHARED", from.Format(time.DateOnly), to.Format(time.DateOnly), `<AccountInformation currency="USD"/>`+flexNAV(to.Format(time.DateOnly), amount))), nil
	})
	clients := []flexClient{loginFlexAdmin(t, a), registerFlexClient(t, a, "one").switchSpace(t), registerFlexClient(t, a, "two").switchSpace(t)}
	responses := make(chan *httptest.ResponseRecorder, 3)
	for i, c := range clients {
		input := fmt.Sprintf(`{"token":"7300%d","navQueryId":"610002"}`, (i+1)*1111)
		c.check(t, 204, "PUT", flexConfigPath, "0", input)
		go func() { responses <- c.send("POST", navSyncPath, "", flexDay) }()
	}
	seen := map[string]bool{}
	for range clients {
		select {
		case token := <-entered:
			seen[token] = true
		case <-time.After(5 * time.Second):
			t.Fatal("cross-workspace blocking")
		}
	}
	if len(seen) != 3 {
		t.Fatal("reused credentials across workspaces")
	}
	for _, c := range clients {
		c.check(t, 409, "DELETE", flexConfigPath, "1", "")
		c.check(t, 409, "PUT", flexConfigPath, "1", flexAll)
	}
	close(release)
	blocked = false
	for range clients {
		if w := <-responses; w.Code != 200 {
			t.Fatal(w.Code, w.Body)
		}
	}
	var ids []string
	for i, c := range clients {
		var points []ingestion.NAVPoint
		raw := c.check(t, 200, "GET", "/api/ibkr/nav", "", "")
		if json.Unmarshal([]byte(raw), &points) != nil || len(points) != 1 || points[0].Account != "SHARED" || points[0].NAV != float64((i+1)*101) {
			t.Fatal("incorrect workspace data", i)
		}
		c.check(t, 202, "POST", refreshPath, "", "")
		var job ingestion.Refresh
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
			if json.Unmarshal([]byte(c.check(t, 200, "GET", refreshPath, "", "")), &job) == nil && job.Status != "running" {
				break
			}
			time.Sleep(2 * time.Millisecond)
		}
		if job.Status != "completed" || job.ID == "" {
			t.Fatal(job)
		}
		ids = append(ids, job.ID)
	}
	for i, c := range clients {
		runs := c.check(t, 200, "GET", "/api/ibkr/runs", "", "")
		for j, id := range ids {
			if strings.Contains(runs, id) != (i == j) {
				t.Fatal("history leaked")
			}
			if i != j {
				c.check(t, 409, "POST", refreshPath+"?retry=failed&run="+id+"&kind=nav", "", "")
			}
		}
	}
	broken, err := a.members.Open(clients[1].current(t))
	if err != nil {
		t.Fatal(err)
	}
	broken.db.Close()
	clients[1].check(t, 503, "GET", flexConfigPath, "", "")
	clients[1].check(t, 503, "POST", navSyncPath, "", flexDay)
	clients[2].check(t, 200, "GET", flexConfigPath, "", "")
}

func TestFlexMemberRecovery(t *testing.T) {
	key := testFlexKey(t)
	a := memberFixture(t, flexOrigin)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	u := c.current(t)
	dir := t.TempDir()
	open := fixtureWorkspace(dir)
	name := "w_" + u.MemberFolder() + "_personal"
	db, err := open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := ingestion.NewPersonal(db, u.MemberFolder())
	flexEditOK(t, s, "PUT", "0", flexAll)
	ctx := context.Background()
	job, err := s.PlanIBKRRefresh(ctx, "2025-09-09")
	if err != nil {
		t.Fatal(err)
	}
	job.Stages[0].Status = "done"
	job.Stages[0].Through = job.Target
	job.Stages[1].Status = "running"
	job.Stages[3].Status = "failed"
	if err := s.SaveIBKRRefresh(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO ibkr_sync_attempts VALUES('direct',1,'nav','2025-09-09','{"status":"running"}')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER stop_update BEFORE UPDATE ON ibkr_refresh BEGIN SELECT RAISE(ABORT,'forced rollback'); END`); err != nil {
		t.Fatal(err)
	}
	var opened []*sql.DB
	var calls []string
	a.members = memberServices(func(got string) (*sql.DB, error) {
		if got != name {
			t.Errorf("unexpected database %s", got)
		}
		conn, err := open(got)
		opened = append(opened, conn)
		return conn, err
	}, func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		calls = append(calls, c.QueryID)
		return flexSample(ctx, c, from, to)
	}, nil)
	defer a.members.Close()
	t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
	c.check(t, 503, "GET", refreshPath, "", "")
	if len(opened) != 1 || opened[0].Ping() == nil {
		t.Fatal("failed connection not closed")
	}
	checkRowCount(t, db, "ibkr_sync_attempts WHERE json_extract(payload,'$.status')='running'", 2)
	if _, err := db.Exec("DROP TRIGGER stop_update"); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HUIKAN_FLEX_KEY_FILE", key)
	var result ingestion.Refresh
	for range 2 {
		if json.Unmarshal([]byte(c.check(t, 200, "GET", refreshPath, "", "")), &result) != nil || result.Status != "paused" || result.Attempt != 1 || result.Stages[0].Status != "done" || result.Stages[1].PauseReason != "interrupted" || result.Stages[2].Status != "paused" || result.Stages[3].Status != "failed" {
			t.Fatal(result)
		}
	}
	if len(opened) != 2 || len(calls) != 0 {
		t.Fatal("reopened or requested broker")
	}
	checkRowCount(t, db, "ibkr_sync_attempts WHERE json_extract(payload,'$.status')='paused'", 2)
	service, err := a.members.Open(u)
	if err != nil {
		t.Fatal(err)
	}
	c.check(t, 202, "POST", refreshPath+"?retry=failed&run="+job.ID+"&kind=nav", "", "")
	saved := awaitFlexRefresh(t, service.ingest())
	if saved.Attempt != 2 || saved.Status != "paused" || saved.Stages[1].Status != "done" || saved.Stages[2].Status != "paused" || len(calls) != 1 || calls[0] != "610002" {
		t.Fatal("selective retry", saved, calls)
	}
	checkRowCount(t, db, "ibkr_sync_attempts", 3)
}
