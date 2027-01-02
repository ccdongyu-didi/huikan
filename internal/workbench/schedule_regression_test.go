package workbench

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"huikan/internal/ingestion"
)

// The same scenarios exercise the SQLite fixture and the opt-in disposable MySQL instance.
func scheduleRegressionClient(t *testing.T) (*authServer, flexClient) {
	t.Helper()
	testFlexKey(t)
	if os.Getenv("HUIKAN_TEST_MYSQL") != "1" {
		a := flexServer(t, flexSample)
		return a, registerFlexClient(t, a, "one").switchSpace(t)
	}
	store := disposableMySQL(t)
	auth, err := testIdentityDB(store)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { auth.Close() })
	admin, err := store.Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Close() })
	h, stop, err := ScheduledHandler(memberFixture(t, flexOrigin).origin, auth, admin, nil, nil, store.Workspace, store.ExistingWorkspace, flexSample, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	a := h.(*authServer)
	users := a.identities()
	invite, err := users.Invite()
	if err != nil {
		t.Fatal(err)
	}
	key, err := users.Register("schedule-member", "password-one", invite)
	if err != nil {
		t.Fatal(err)
	}
	c := flexClient{server: a, key: key}
	c.scope = c.current(t).Scope()
	return a, c.switchSpace(t)
}

func TestScheduleGapPairing(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-10 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", tradeSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	const attrs = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20251017" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
	const open = `<Trade` + attrs + ` tradeID="1" dateTime="20250910;110000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="2" ibCommission="-1"/>`
	const closed = `<Trade` + attrs + ` tradeID="2" dateTime="20250911;120000" buySell="SELL" openCloseIndicator="C" quantity="-1" tradePrice="3" ibCommission="-1"/>`
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		l, r := f.Format(time.DateOnly), to.Format(time.DateOnly)
		rows := ""
		if l <= "2025-09-10" && r >= "2025-09-10" {
			rows += open
		}
		if l <= "2025-09-11" && r >= "2025-09-11" {
			rows += closed
		}
		return flexDocument(flexStatement("C", l, r, "<Trades>"+rows+"</Trades>")), nil
	}
	at = schedTime("2026-09-11 01:30")
	runDue(a)
	at = at.Add(2 * time.Hour)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if st.Complete != 1 || st.GapCount != 0 {
		t.Fatal(st)
	}
	checkRowCount(t, svc.db, "ibkr_trade_executions", 2)
	checkRowCount(t, svc.db, "trades", 1)
	c.check(t, 200, "POST", tradeSyncPath, "", `{"from":"2025-09-10","to":"2025-09-11"}`)
	checkRowCount(t, svc.db, "trades", 1)
}

func TestScheduleNewQueryAccount(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", tradeSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	runDue(a)
	if scheduleStatusFor(t, c).Complete != 1 {
		t.Fatal("first import incomplete")
	}
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		return flexDocument(flexStatement("B", f.Format(time.DateOnly), to.Format(time.DateOnly), "<Trades/>")), nil
	}
	at = at.AddDate(0, 0, 1)
	runDue(a)
	if scheduleStatusFor(t, c).Reports[0].Status != "paused" {
		t.Fatal("unexpected account was not paused")
	}
	c.check(t, 200, "POST", tradeSyncPath, "", `{"from":"2025-09-10","to":"2025-09-10"}`)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if st.Complete != 1 {
		t.Error("cannot switch to B after successful revalidation and confirmation")
	}
}

func TestScheduleRetryRange(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-10 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", cashSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	var history []string
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		if to.Year() == 2025 {
			history = append(history, f.Format(time.DateOnly)+".."+to.Format(time.DateOnly))
			return nil, errors.New("simulated timeout")
		}
		return flexSample(ctx, cred, f, to)
	}
	at = schedTime("2026-11-06 01:30")
	runDue(a)
	for _, delay := range []time.Duration{15, 30, 60, 120} {
		at = at.Add(delay * time.Second)
		runDue(a)
	}
	if len(history) != 4 {
		t.Fatalf("unexpected attempts %v", history)
	}
	for _, batch := range history {
		if batch != "2025-09-10..2025-11-05" {
			t.Fatalf("historical request changed %v", history)
		}
	}
}

func TestScheduleManualFills(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	for _, p := range []string{tradeSyncPath, navSyncPath} {
		c.check(t, 200, "POST", p, "", flexDay)
	}
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		return nil, ingestion.ErrFlexUnavailable
	}
	runDue(a)
	svc.ingest().FetchReport = flexSample
	for _, p := range []string{tradeSyncPath, navSyncPath} {
		c.check(t, 200, "POST", p, "", `{"from":"2025-09-09","to":"2025-09-10"}`)
	}
	var got []string
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		got = append(got, f.Format(time.DateOnly)+".."+to.Format(time.DateOnly))
		return nil, ingestion.ErrFlexUnavailable
	}
	at = at.Add(2 * time.Hour)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if len(got) != 0 || st.Complete != 2 || st.GapCount != 0 {
		t.Fatalf("manual import failed to clear gaps, calls %v, status %+v", got, st)
	}
}

func TestScheduleIsolation(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	for _, p := range []string{tradeSyncPath, navSyncPath, cashSyncPath, positionSyncPath} {
		c.check(t, 200, "POST", p, "", flexDay)
	}
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	trigger := `CREATE TRIGGER failTrades BEFORE INSERT ON ibkr_trade_backfill BEGIN SELECT RAISE(ABORT,'simulated local write error'); END`
	if os.Getenv("HUIKAN_TEST_MYSQL") == "1" {
		trigger = `CREATE TRIGGER failTrades BEFORE INSERT ON ibkr_trade_backfill FOR EACH ROW SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='simulated local write error'`
	}
	execSchedule(t, svc.db, trigger)
	calls := 0
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		calls++
		return flexSample(ctx, cred, f, to)
	}
	for i := 0; i < 3; i++ {
		runDue(a)
		at = at.Add(time.Minute)
	}
	st := scheduleStatusFor(t, c)
	if st.Complete != 3 || calls != 4 || st.Reports[0].Reason == "" {
		t.Fatalf("failed report blocked peers or retried early, calls %d, status %+v", calls, st)
	}
	execSchedule(t, svc.db, "DROP TRIGGER failTrades")
	at = schedTime("2025-09-11 03:30")
	runDue(a)
	if calls != 5 || scheduleStatusFor(t, c).Complete != 4 {
		t.Fatal("failed item did not recover independently")
	}
}

func TestScheduleHistoricalSettlement(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	c.check(t, 200, "POST", positionSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		d := to.Format(time.DateOnly)
		if d == "2025-09-10" {
			event := `<OptionEAE><OptionEAE assetCategory="OPT" currency="USD" putCall="C" conid="123" date="20250910" transactionType="Expiration" quantity="1" tradeID="90001"/></OptionEAE>`
			return flexDocument(flexStatement("C", d, d, "<OpenPositions/>"), flexStatement("B", d, d, event)), nil
		}
		return flexSample(ctx, cred, f, to)
	}
	at = at.AddDate(0, 0, 1)
	runDue(a)
	st := scheduleStatusFor(t, c)
	if st.Reports[3].Status != "paused" || st.GapCount != 1 {
		t.Error(st)
	}
	checkRowCount(t, svc.db, "pmcc_settlements", 0)
	checkRowCount(t, svc.db, "pmcc_position_days WHERE report_date='2025-09-10'", 0)
	checkRowCount(t, svc.db, "pmcc_position_days WHERE report_date='2025-09-11'", 1)
}

func TestScheduleAccountSubset(t *testing.T) {
	a, c := scheduleRegressionClient(t)
	svc := personalService(t, c)
	at := schedTime("2025-09-11 01:30")
	a.schedule.now = func() time.Time { return at }
	c.check(t, 204, "PUT", flexConfigPath, "0", flexAll)
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		l, r := f.Format(time.DateOnly), to.Format(time.DateOnly)
		return flexDocument(flexStatement("C", l, r, "<Trades/>"), flexStatement("B", l, r, "<Trades/>")), nil
	}
	c.check(t, 200, "POST", tradeSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	runDue(a)
	if scheduleStatusFor(t, c).Complete != 1 {
		t.Fatal("original two-account archive failed")
	}
	svc.ingest().FetchReport = flexSample
	c.check(t, 200, "POST", tradeSyncPath, "", flexDay)
	putSchedule(t, c, scheduleStatusFor(t, c), true, 200)
	calls := 0
	svc.ingest().FetchReport = func(ctx context.Context, cred ingestion.FlexCredentials, f, to time.Time) ([]byte, error) {
		calls++
		return flexSample(ctx, cred, f, to)
	}
	runDue(a)
	st := scheduleStatusFor(t, c)
	if calls != 1 || st.Complete != 1 {
		t.Fatalf("new scope reused old archive, calls %d, status %+v", calls, st)
	}
	at = at.AddDate(0, 0, 1)
	runDue(a)
	st = scheduleStatusFor(t, c)
	if calls != 2 || st.Reports[0].Status != "done" {
		t.Error("accepted the old archive for completion then rejected same archive on first new day")
	}
}
