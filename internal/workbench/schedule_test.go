package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/workspace"
)

func schedTime(s string) time.Time {
	at, err := time.ParseInLocation("2006-01-02 15:04", s, calendar.NewYork())
	if err != nil {
		panic(err)
	}
	return at
}

func scheduleStatusFor(t *testing.T, c flexClient) ingestion.ScheduleStatus {
	t.Helper()
	var st ingestion.ScheduleStatus
	raw := c.check(t, 200, "GET", schedulePath, "", "")
	for _, secret := range []string{`"77123456"`, `"61000`, "scopeKeys", "QueryID", "ciphertext"} {
		if strings.Contains(raw, secret) {
			t.Fatal("sensitive schedule")
		}
	}
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		t.Fatal(err)
	}
	return st
}

func putSchedule(t *testing.T, c flexClient, st ingestion.ScheduleStatus, on bool, code int) {
	t.Helper()
	body := `{"enabled":true}`
	rev := st.FlexRevision
	if !on {
		body = `{"enabled":false}`
		rev = ""
	}
	c.check(t, code, "PUT", schedulePath, rev, body, "X-Schedule-Revision", st.Revision)
}

func runDue(a *authServer) { a.schedule.scan(context.Background()); a.schedule.workers.Wait() }
func personalService(t *testing.T, c flexClient) *service {
	t.Helper()
	s, err := c.server.members.Open(c.current(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestScheduleAccess(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	initial, e := a.identities().Login("dongyu", "test-secret")
	if e != nil {
		t.Fatal(e)
	}
	flexClient{server: a, key: initial, scope: "1-false"}.check(t, 403, "GET", schedulePath, "", "")
	member := registerFlexClient(t, a, "one")
	member.check(t, 403, "GET", schedulePath, "", "")
	member.check(t, 403, "GET", "/guest"+schedulePath, "", "", "X-Workspace", "guest")
	flexClient{server: a}.check(t, 401, "GET", schedulePath, "", "")
	for _, c := range []flexClient{member.switchSpace(t), loginFlexAdmin(t, a)} {
		st := scheduleStatusFor(t, c)
		if st.Enabled {
			t.Fatal("unexpected default")
		}
		putSchedule(t, c, st, true, 400)
		c.check(t, 403, "PUT", schedulePath, "0", "{}", "X-Workspace", "")
		c.check(t, 403, "PUT", schedulePath, "0", "{}", "Origin", "https://invalid.test")
		c.check(t, 409, "PUT", schedulePath, "0", "{}", "X-Workspace", "stale")
		c.check(t, 400, "PUT", schedulePath, "0", `{"enabled":true,"account":"C"}`, "X-Schedule-Revision", st.Revision)
		c.check(t, 400, "GET", schedulePath+"?user=1", "", "")
		c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
		putSchedule(t, c, scheduleStatusFor(t, c), true, 400)
		c.check(t, 200, "POST", navSyncPath, "", flexDay)
		old := scheduleStatusFor(t, c)
		c.check(t, 200, "POST", cashSyncPath, "", flexDay)
		putSchedule(t, c, old, true, 409)
		st = scheduleStatusFor(t, c)
		putSchedule(t, c, st, true, 200)
		putSchedule(t, c, st, true, 409)
		st = scheduleStatusFor(t, c)
		if !st.Enabled || st.Total != 2 {
			t.Fatalf("%+v", st)
		}
		c.check(t, 204, "DELETE", flexConfigPath, "1", "")
		if scheduleStatusFor(t, c).Enabled {
			t.Fatal("delete left authorization")
		}
	}
}

func TestScheduleFourWindows(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	for _, path := range []string{navSyncPath, tradeSyncPath, cashSyncPath, positionSyncPath} {
		c.check(t, 200, "POST", path, "", flexDay)
	}
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	var sent []string
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		sent = append(sent, c.QueryID)
		if at.Hour() < map[string]int{"610001": 3, "610002": 3, "610003": 5, "610004": 8}[c.QueryID] {
			return nil, ingestion.ErrFlexUnavailable
		}
		return flexSample(ctx, c, f, to)
	}
	for i, slot := range []string{"01:30", "03:30", "05:30", "08:30"} {
		at = schedTime("2025-09-11 " + slot)
		sent = nil
		runDue(a)
		runDue(a)
		st := scheduleStatusFor(t, c)
		if len(sent) != []int{4, 4, 2, 1}[i] || st.Complete != []int{0, 2, 3, 4}[i] {
			t.Fatalf("%s requests=%v status=%+v", slot, sent, st)
		}
	}
	checkRowCount(t, svc.db, "ibkr_refresh", 0)
	raw := c.check(t, 200, "GET", "/api/ibkr/runs", "", "")
	if strings.Contains(raw, "scopeKeys") || !strings.Contains(raw, `"kind":"scheduled"`) || !strings.Contains(raw, `"origin":"retry"`) {
		t.Fatal("missing or unsafe scheduled history")
	}
}

func TestScheduleSettlementScope(t *testing.T) {
	testFlexKey(t)
	for _, variant := range []string{"extra", "both", "event", "restart"} {
		t.Run(variant, func(t *testing.T) {
			a := flexServer(t, flexSample)
			c := registerFlexClient(t, a, "one").switchSpace(t)
			svc := personalService(t, c)
			c.check(t, 204, "PUT", flexConfigPath, "0", `{"token":"77123456","positionsQueryId":"610004"}`)
			at := schedTime("2025-09-11 01:30")
			a.schedule.now = func() time.Time { return at }
			svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
				day := to.Format(time.DateOnly)
				rows := []string{flexStatement("A", day, day, "<OpenPositions/>")}
				if day == "2025-09-09" {
					if variant == "both" || variant == "event" {
						rows = append(rows, flexStatement("B", day, day, "<OpenPositions/>"))
					}
				} else {
					if variant == "restart" && at.Hour() == 1 {
						return nil, ingestion.ErrFlexUnavailable
					}
					event := `<OptionEAE><OptionEAE assetCategory="OPT" currency="USD" putCall="C" conid="123" date="20250910" transactionType="Expiration" quantity="1" tradeID="90001"/></OptionEAE>`
					if variant == "both" {
						event = "<OpenPositions/>" + event
					}
					rows = append(rows, flexStatement("B", day, day, event))
				}
				return flexDocument(rows...), nil
			}
			c.check(t, 200, "POST", positionSyncPath, "", flexDay)
			putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
			runDue(a)
			if variant == "restart" {
				fetch := svc.ingest().FetchReport
				a.members.Close()
				svc = personalService(t, c)
				svc.ingest().FetchReport = fetch
				at = at.Add(2 * time.Hour)
				runDue(a)
			}
			st := scheduleStatusFor(t, c)
			if variant == "extra" || variant == "restart" {
				checkRowCount(t, svc.db, "pmcc_settlements", 0)
				checkRowCount(t, svc.db, "pmcc_position_days", 1)
				if st.Reports[3].Status != "paused" || st.Complete != 0 {
					t.Fatal(st)
				}
			} else {
				checkRowCount(t, svc.db, "pmcc_settlements", 1)
				actual := st.Reports[3].Actual
				if len(actual) != 2 || actual[1].Through == nil || variant == "event" && *actual[1].Through != "2025-09-09" {
					t.Fatal(actual)
				}
				if (st.Complete == 1) != (variant == "both") {
					t.Fatal(st)
				}
			}
		})
	}
}

func TestScheduleUploadAndRevoke(t *testing.T) {
	testFlexKey(t)
	for _, kind := range []string{"nav", "cash"} {
		t.Run(kind, func(t *testing.T) {
			a := flexServer(t, flexSample)
			c := registerFlexClient(t, a, "one").switchSpace(t)
			svc := personalService(t, c)
			other := registerFlexClient(t, a, "two").switchSpace(t)
			at := schedTime("2025-09-11 01:30")
			a.schedule.now = func() time.Time { return at }
			c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
			path, upload, section, table := navSyncPath, "/api/ibkr/nav/import", flexNAV("2025-09-10", "1200"), "ibkr_daily_nav"
			if kind == "cash" {
				path, upload, section, table = cashSyncPath, "/api/ibkr/cash-flow/import", `<ChangeInNAV currency="USD" depositsWithdrawals="500"/><CashTransactions><CashTransaction type="Deposit" reportDate="20250910" amount="500" currency="USD"/></CashTransactions>`, "ibkr_cash_flow_days"
			}
			c.check(t, 200, "POST", path, "", flexDay)
			putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
			start := make(chan struct{})
			resume := make(chan struct{})
			svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
				close(start)
				<-resume
				return flexSample(ctx, c, f, to)
			}
			a.schedule.scan(context.Background())
			select {
			case <-start:
			case <-time.After(3 * time.Second):
				t.Fatal("no download")
			}
			body := string(flexDocument(flexStatement("C", "2025-09-10", "2025-09-10", `<AccountInformation currency="USD"/>`+section)))
			c.check(t, 409, "POST", upload, "", body)
			other.check(t, 200, "POST", upload, "", body)
			putSchedule(t, c, scheduleStatusFor(t, c), false, 200)
			close(resume)
			a.schedule.workers.Wait()
			checkRowCount(t, svc.db, "ibkr_sync_attempts WHERE kind='scheduled' AND json_extract(payload,'$.status')='paused'", 1)
			checkRowCount(t, svc.db, table+" WHERE report_date='2025-09-10'", 0)
			c.check(t, 200, "POST", upload, "", body)
			checkRowCount(t, svc.db, table+" WHERE report_date='2025-09-10'", 1)
			if scheduleStatusFor(t, c).Enabled {
				t.Fatal("revocation failed")
			}
		})
	}
}

func TestScheduleRetryAndRollback(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", navSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	calls := 0
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		calls++
		return nil, errors.New("contains token 77123456")
	}
	for i := 0; i < 7; i++ {
		if i == 2 {
			fetch := svc.ingest().FetchReport
			a.members.Close()
			svc = personalService(t, c)
			svc.ingest().FetchReport = fetch
		}
		runDue(a)
		at = at.Add(time.Minute)
	}
	if calls != 4 {
		t.Fatal(calls)
	}
	at = schedTime("2025-09-11 03:30")
	svc.ingest().FetchReport = flexSample
	execSchedule(t, svc.db, `CREATE TRIGGER stop_commit BEFORE UPDATE ON ibkr_sync_attempts WHEN NEW.kind='scheduled' AND json_extract(NEW.payload,'$.status')='completed' BEGIN SELECT RAISE(ABORT,'injected'); END`)
	runDue(a)
	checkRowCount(t, svc.db, "ibkr_daily_nav", 1)
	execSchedule(t, svc.db, "DROP TRIGGER stop_commit")
	at = at.Add(time.Minute)
	runDue(a)
	checkRowCount(t, svc.db, "ibkr_daily_nav", 2)
}

func execSchedule(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.Exec(q); err != nil {
		t.Fatal(err)
	}
}

func TestMySQLScheduledSync(t *testing.T) {
	testFlexKey(t)
	store := disposableMySQL(t)
	sys, err := testIdentityDB(store)
	if err != nil {
		t.Fatal(err)
	}
	defer sys.Close()
	admin, err := store.Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	base := memberFixture(t, flexOrigin)
	calls := 0
	fetch := func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		calls++
		return flexSample(ctx, c, f, to)
	}
	start := func() (*authServer, func()) {
		h, stop, err := ScheduledHandler(base.origin, sys, admin, nil, nil, store.Workspace, store.ExistingWorkspace, fetch, "")
		if err != nil {
			t.Fatal(err)
		}
		a := h.(*authServer)
		a.schedule.workers.Wait()
		return a, stop
	}
	a, stop := start()
	policy := a.identities()
	invite, e := policy.Invite()
	if e != nil {
		t.Fatal(e)
	}
	key, e := policy.Register("member", "password-one", invite)
	if e != nil {
		t.Fatal(e)
	}
	c := flexClient{server: a, key: key}
	c.scope = c.current(t).Scope()
	c = c.switchSpace(t)
	user := c.current(t)
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	for _, path := range []string{tradeSyncPath, navSyncPath, cashSyncPath, positionSyncPath} {
		c.check(t, 200, "POST", path, "", flexDay)
	}
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	old, e := policy.ScheduleFor(context.Background(), user)
	if e != nil {
		t.Fatal(e)
	}
	if old.ID == "" {
		t.Fatal("missing index")
	}
	c = c.switchSpace(t)
	c.check(t, 204, "POST", "/api/auth/logout", "", "")
	stop()
	// Simulate a member who has not signed in since the schema upgrade.
	name, err := workspace.DatabaseName(user.MemberFolder(), false)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := store.ExistingWorkspace(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"ibkr_trade_execution_refs", "review_group_members", "review_groups", "review_group_pending", "review_group_state"} {
		if _, err = legacy.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
	}
	legacy.Close()
	calls = 0
	a, stop = start()
	if calls == 0 {
		t.Fatal("offline schedule was not resumed")
	}
	svc, e := a.members.OpenScheduled(old)
	if e != nil {
		t.Fatal(e)
	}
	checkRowCount(t, svc.db, "review_group_state WHERE scope_key='lock'", 1)
	if same, e := a.members.Open(user); e != nil || same != svc {
		t.Fatalf("login after offline upgrade: %v", e)
	}
	checkReviewOpenOrder(t, user, old, store)
	checkRowCount(t, svc.db, "ibkr_sync_attempts WHERE kind='scheduled' AND json_extract(payload,'$.origin')='scheduled' AND json_extract(payload,'$.status') IN ('completed','partial')", 4)
	checkRowCount(t, admin, "ibkr_sync_attempts", 0)
	stop()
	if e = policy.SetEnabled(user.ID, false); e != nil {
		t.Fatal(e)
	}
	if e = policy.SetEnabled(user.ID, true); e != nil {
		t.Fatal(e)
	}
	if policy.CheckSchedule(context.Background(), old) == nil {
		t.Fatal("disabled grant revived")
	}
	calls = 0
	for _, scope := range []string{"all", old.Space(), "all"} {
		// Simulate the restored rows at the boundary just before offline reset.
		// A business-only rollback can also undo a disconnect while the old
		// pending index is still in the system database.
		db, err := store.ExistingWorkspace("w_" + old.Space() + "_personal")
		if err != nil {
			t.Fatal(err)
		}
		if scope == old.Space() {
			for _, q := range []string{
				"CREATE TEMPORARY TABLE before_config AS SELECT * FROM ibkr_flex_config",
				"CREATE TEMPORARY TABLE before_receipts AS SELECT * FROM ibkr_sync_receipts",
				"UPDATE ibkr_sync_plans SET revoked=1",
				"DELETE FROM ibkr_flex_config",
				"DELETE FROM ibkr_sync_receipts",
				"INSERT INTO ibkr_flex_config SELECT * FROM before_config",
				"INSERT INTO ibkr_sync_receipts SELECT * FROM before_receipts",
				"UPDATE ibkr_sync_plans SET revoked=0",
			} {
				execSchedule(t, db, q)
			}
		}
		if _, err = sys.Exec("UPDATE ibkr_schedule_index SET grant_id=?,revision=?,due_at=1", old.ID, old.Revision); err != nil {
			t.Fatal(err)
		}
		if e = policy.CheckSchedule(context.Background(), old); e != nil {
			t.Fatal("fixture must reproduce a valid-looking grant", e)
		}
		var before, after int
		count := "SELECT COUNT(*) FROM ibkr_sync_attempts WHERE kind='scheduled'"
		if e = db.QueryRow(count).Scan(&before); e != nil {
			t.Fatal(e)
		}
		if e = policy.ResetSchedules(scope); e != nil {
			t.Fatal(e)
		}
		if e = policy.ResetSchedules(scope); e != nil {
			t.Fatal(e)
		}
		a, stop = start()
		if e = db.QueryRow(count).Scan(&after); e != nil {
			t.Fatal(e)
		}
		db.Close()
		if calls != 0 || after != before {
			t.Fatal("resumed restored work", calls, before, after)
		}
		stop()
	}
	a, stop = start()
	defer stop()
	key, e = policy.Login("member", "password-one")
	if e != nil {
		t.Fatal(e)
	}
	c = flexClient{server: a, key: key}
	c.scope = c.current(t).Scope()
	if c.current(t).Demo {
		c = c.switchSpace(t)
	}
	st := scheduleStatusFor(t, c)
	if st.Enabled {
		t.Fatal("restored plan was enabled")
	}
	putSchedule(t, c, st, true, 200)
	fresh, e := policy.ScheduleFor(context.Background(), user)
	if e != nil || fresh.ID == old.ID || fresh.ID == "" || policy.CheckSchedule(context.Background(), old) == nil {
		t.Fatal("reused old authorization", e)
	}
}

func TestScheduleActivationAndScope(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", navSyncPath, "", flexDay)
	old := scheduleStatusFor(t, c)
	execSchedule(t, a.db, `CREATE TRIGGER stop_activation BEFORE INSERT ON ibkr_schedule_index BEGIN SELECT RAISE(ABORT,'injected'); END`)
	putSchedule(t, c, old, true, 503)
	checkRowCount(t, svc.db, "ibkr_sync_plans", 1)
	if scheduleStatusFor(t, c).Enabled {
		t.Fatal("orphan was activated")
	}
	execSchedule(t, a.db, "DROP TRIGGER stop_activation")
	putSchedule(t, c, old, true, 200)
	c.check(t, 204, "PUT", flexConfigPath, "1", `{"token":"88123456"}`)
	called := 0
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		if c.Token != "88123456" {
			t.Error("wrong credential")
		}
		called++
		return flexSample(ctx, c, f, to)
	}
	runDue(a)
	if called != 1 || scheduleStatusFor(t, c).Complete != 1 {
		t.Fatal("token rotation", called)
	}
	c.check(t, 204, "PUT", flexConfigPath, "2", `{"navQueryId":"619999"}`)
	c.check(t, 204, "PUT", flexConfigPath, "3", `{"navQueryId":"610002"}`)
	at = at.AddDate(0, 0, 1)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if called != 1 || st.Reports[1].Status != "paused" {
		t.Fatal("reused invalid grant", st)
	}
	putSchedule(t, c, st, false, 200)
	if scheduleStatusFor(t, c).Enabled {
		t.Fatal("grant not stopped")
	}
}

func TestScheduleCrossYearAndWeekly(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2026-12-30 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", positionSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	// No run was created during downtime, including the intervening session.
	var got []string
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		day := to.Format(time.DateOnly)
		got = append(got, day)
		if !from.Equal(to) {
			t.Error("wrong historical position request")
		}
		if day == "2026-12-29" {
			return nil, ingestion.ErrFlexUnavailable
		}
		return flexSample(ctx, c, from, to)
	}
	at = schedTime("2027-01-01 01:30")
	runDue(a)
	at = at.Add(time.Minute)
	runDue(a)
	if strings.Join(got, ",") != "2026-12-31,2026-12-29,2026-12-30" {
		t.Fatal(got)
	}
	st := scheduleStatusFor(t, c)
	if st.Complete != 1 || st.GapCount != 1 || *st.Reports[3].Through != "2026-12-31" {
		t.Fatal(st)
	}
	// Verify skip of an already-completed day even if the index update was lost.
	execSchedule(t, a.db, "UPDATE ibkr_schedule_index SET due_at=1")
	runDue(a)
	if len(got) != 3 {
		t.Fatal(got)
	}
	at = schedTime("2027-01-02 01:30")
	runDue(a)
	at = schedTime("2027-01-03 05:30")
	runDue(a)
	st = scheduleStatusFor(t, c)
	for _, g := range st.Reports[3].Gaps {
		if g.Date == "2026-12-29" && (g.Next == nil || !g.Next.Equal(schedTime("2027-01-10 05:30"))) {
			t.Fatal(g)
		}
	}
	before := len(got)
	at = schedTime("2027-01-03 08:30")
	runDue(a)
	for _, day := range got[before:] {
		if day == "2026-12-29" {
			t.Fatal("weekly retry became daily")
		}
	}
}

func TestScheduleEvidenceAndManualFirst(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", navSyncPath, "", `{"from":"2025-09-08","to":"2025-09-08"}`)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	started := make(chan struct{})
	release := make(chan struct{})
	done := make(chan int)
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		close(started)
		<-release
		return flexSample(ctx, c, f, to)
	}
	go func() { done <- c.send("POST", navSyncPath, "", `{"from":"2025-09-10","to":"2025-09-10"}`).Code }()
	<-started
	runDue(a)
	checkRowCount(t, svc.db, "ibkr_sync_attempts WHERE kind='scheduled'", 0)
	close(release)
	if <-done != 200 {
		t.Fatal("manual sync failed")
	}
	// Neither a different currency nor a different account covers Sep 9.
	execSchedule(t, svc.db, "INSERT INTO ibkr_daily_nav VALUES ('C','2025-09-09','EUR',20,'x'),('D','2025-09-09','USD',10,'x')")
	calls := 0
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		calls++
		if f.Format(time.DateOnly) != "2025-09-09" || !f.Equal(to) {
			t.Errorf("unexpected gap %s %s", f, to)
		}
		return flexSample(ctx, c, f, to)
	}
	at = at.Add(time.Minute)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if calls != 1 || st.Complete != 1 || st.GapCount != 0 {
		t.Fatal(calls, st)
	}
	at = at.Add(2 * time.Hour)
	runDue(a)
	if calls != 1 {
		t.Fatal("duplicate")
	}
}

func TestScheduleDisableMidFlight(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", navSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	start := make(chan struct{})
	done := make(chan struct{})
	svc.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		close(start)
		<-done
		return flexSample(ctx, c, f, to)
	}
	a.schedule.scan(context.Background())
	<-start
	c.check(t, 204, "DELETE", flexConfigPath, "1", "")
	close(done)
	a.schedule.workers.Wait()
	checkRowCount(t, svc.db, "ibkr_daily_nav", 1)
	checkRowCount(t, svc.db, "ibkr_sync_plans WHERE revoked=0", 0)
	c.check(t, 204, "PUT", flexConfigPath, "2", flexAll)
	if scheduleStatusFor(t, c).Enabled {
		t.Fatal("inherited deleted authorization")
	}
}

func TestScheduleUploadFirst(t *testing.T) {
	testFlexKey(t)
	for _, kind := range []string{"nav", "cash"} {
		t.Run(kind, func(t *testing.T) {
			a := flexServer(t, flexSample)
			c := registerFlexClient(t, a, "one").switchSpace(t)
			svc := personalService(t, c)
			at := schedTime("2025-09-11 01:30")
			a.schedule.now = func() time.Time { return at }
			path, upload, section := navSyncPath, "/api/ibkr/nav/import", flexNAV("2025-09-10", "1200")
			if kind == "cash" {
				path, upload, section = cashSyncPath, "/api/ibkr/cash-flow/import", flexCash("0")
			}
			c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
			c.check(t, 200, "POST", path, "", flexDay)
			putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
			calls := 0
			svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
				calls++
				return flexSample(ctx, cred, f, to)
			}
			body := flexDocument(flexStatement("C", "2025-09-10", "2025-09-10", `<AccountInformation currency="USD"/>`+section))
			reader, writer := io.Pipe()
			defer writer.Close()
			req := httptest.NewRequest("POST", flexOrigin+upload, reader)
			req.Header.Set("X-Workspace", c.scope)
			req.Header.Set("Origin", flexOrigin)
			req.Header.Set("X-IBKR-Import", "1")
			req.AddCookie(&http.Cookie{Name: a.cookieName(), Value: c.key})
			w := httptest.NewRecorder()
			done := make(chan struct{})
			go func() { defer close(done); defer reader.Close(); a.ServeHTTP(w, req) }()
			// The first byte is only consumed after the upload acquired the report.
			if _, err := writer.Write(body[:1]); err != nil {
				t.Fatal(err)
			}
			runDue(a)
			if calls != 0 {
				t.Fatal("downloaded while upload owned the report")
			}
			checkRowCount(t, svc.db, "ibkr_sync_attempts WHERE kind='scheduled'", 0)
			if _, err := writer.Write(body[1:]); err != nil {
				t.Fatal(err)
			}
			writer.Close()
			<-done
			if w.Code != 200 {
				t.Fatal(w.Code, w.Body)
			}
			at = at.Add(time.Minute)
			runDue(a)
			if calls != 1 || scheduleStatusFor(t, c).Complete != 1 {
				t.Fatal("unverified XML should not suppress query", calls)
			}
		})
	}
}

func TestScheduleReconfirmAndReuse(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", positionSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	calls := 0
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		if cred.QueryID == "610004" {
			calls++
			return nil, ingestion.ErrFlexUnavailable
		}
		return flexSample(ctx, cred, f, to)
	}
	runDue(a)
	c.check(t, 200, "POST", navSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if st.Total != 2 || st.Complete != 1 || calls != 1 || len(st.Reports[3].Gaps) != 1 {
		t.Fatal(st, calls)
	}
	// The old page has the same business revision, but a different restore epoch.
	a.schedule.epoch = "restored"
	putSchedule(t, c, st, false, 409)
	// A reused numeric user id with a different folder must not match this grant.
	execSchedule(t, a.db, "UPDATE workspaces SET folder='aaaabbbbccccddddeeeeffffaaaabbbb' WHERE owner=(SELECT owner FROM ibkr_schedule_index)")
	at = at.AddDate(0, 0, 1)
	runDue(a)
	if calls != 1 {
		t.Fatal("reused the old workspace")
	}
}

func TestScheduleOlderSnapshot(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-12 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", positionSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	svc.ingest().FetchReport = func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		return flexDocument(flexStatement("C", "2025-09-10", "2025-09-10", "<OpenPositions/>")), nil
	}
	runDue(a)
	st := scheduleStatusFor(t, c)
	r := st.Reports[3]
	if st.Complete != 0 || r.Through == nil || *r.Through != "2025-09-10" || r.Target != "2025-09-11" || len(r.Gaps) != 1 {
		t.Fatal(r)
	}
	svc.ingest().FetchReport = flexSample
	at = at.Add(2 * time.Hour)
	runDue(a)
	if scheduleStatusFor(t, c).Complete != 1 {
		t.Fatal("missing empty position receipt")
	}
}

func TestScheduleUnavailableWorkspace(t *testing.T) {
	testFlexKey(t)
	base := memberFixture(t, flexOrigin)
	dir := t.TempDir()
	open := fixtureWorkspace(dir)
	admin := flexDB(t)
	h, stop, e := newHandler(base.origin, base.db, admin, nil, open, flexSample)
	if e != nil {
		t.Fatal(e)
	}
	a := h.(*authServer)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	var denied string
	for _, name := range []string{"one", "two"} {
		c := registerFlexClient(t, a, name).switchSpace(t)
		cfg := flexAll
		if name == "one" {
			denied = c.current(t).MemberFolder()
			cfg = strings.Replace(cfg, "77123456", "88123456", 1)
		}
		c.check(t, 204, "PUT", flexConfigPath, "0", cfg)
		c.check(t, 200, "POST", navSyncPath, "", flexDay)
		putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	}
	stop()
	// Force a cold cache. One broken database may not stall or redirect the other.
	blocked := make(chan struct{})
	release := make(chan struct{})
	sent := make(chan string, 10)
	existing := func(n string) (*sql.DB, error) {
		if strings.Contains(n, denied) {
			close(blocked)
			<-release
			return nil, errors.New("cannot open")
		}
		return open(n)
	}
	broker := func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		sent <- cred.Token
		return flexSample(ctx, cred, f, to)
	}
	h, stop, e = ScheduledHandler(base.origin, base.db, admin, nil, nil, open, existing, broker, "")
	if e != nil {
		t.Fatal(e)
	}
	defer stop()
	defer close(release)
	select {
	case <-blocked:
	case <-time.After(3 * time.Second):
		t.Fatal("expected offline open")
	}
	select {
	case token := <-sent:
		if token != "77123456" {
			t.Fatal("sent unrelated credentials")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("healthy workspace blocked")
	}
}

func TestScheduleDisableAccount(t *testing.T) {
	testFlexKey(t)
	a := flexServer(t, flexSample)
	admin := loginFlexAdmin(t, a)
	c := registerFlexClient(t, a, "one").switchSpace(t)
	svc := personalService(t, c)
	id := c.current(t).ID
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	for _, path := range []string{navSyncPath, cashSyncPath} {
		c.check(t, 200, "POST", path, "", flexDay)
	}
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	sent := make(chan struct{})
	canceled := make(chan struct{})
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		close(sent)
		<-ctx.Done()
		close(canceled)
		return flexSample(ctx, cred, f, to)
	}
	a.schedule.scan(context.Background())
	select {
	case <-sent:
	case <-time.After(3 * time.Second):
		t.Fatal("no first request")
	}
	for _, enabled := range []bool{false, true} {
		admin.check(t, 204, "POST", "/api/admin/users", "", fmt.Sprintf(`{"id":%d,"enabled":%t}`, id, enabled))
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("disable did not cancel download")
	}
	a.schedule.workers.Wait()
	at = at.AddDate(0, 0, 1)
	runDue(a)
	c.check(t, 401, "GET", schedulePath, "", "")
	checkRowCount(t, svc.db, "ibkr_daily_nav", 1)
	checkRowCount(t, svc.db, "ibkr_sync_attempts WHERE kind='scheduled'", 1)
	checkRowCount(t, a.db, "ibkr_schedule_index WHERE grant_id<>''", 0)
}
