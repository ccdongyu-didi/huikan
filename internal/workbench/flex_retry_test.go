package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"huikan/internal/ingestion"
)

func awaitFlexRefresh(t *testing.T, s *ingestion.Service) *ingestion.Refresh {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for s.RefreshRunning() {
		if time.Now().After(deadline) {
			t.Fatal("refresh still running")
		}
		time.Sleep(2 * time.Millisecond)
	}
	saved, err := s.ReadIBKRRefresh(context.Background())
	if err != nil || saved == nil {
		t.Fatal("missing refresh", err)
	}
	return saved
}
func startFlexRefresh(t *testing.T, s *ingestion.Service, target, id, kind string) *ingestion.Refresh {
	t.Helper()
	ctx := context.Background()
	if target != "" {
		job, err := s.PlanIBKRRefresh(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveIBKRRefresh(ctx, job); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.StartIBKRRefreshSelection(ctx, target != "", id != "", id, kind, s.FetchReport); err != nil {
		t.Fatal(err)
	}
	return awaitFlexRefresh(t, s)
}

func TestFlexRetryScope(t *testing.T) {
	testFlexKey(t)
	for _, variant := range []string{"account", "currency", "extra", "query", "removed", "fallback", "rotate", "migrate", "unknown", "missing-key"} {
		t.Run(variant, func(t *testing.T) { checkFlexRetry(t, flexDB(t), variant) })
	}
}
func TestMySQLFlexRetry(t *testing.T) {
	testFlexKey(t)
	for _, variant := range []string{"account", "query", "rotate"} {
		t.Run(variant, func(t *testing.T) {
			db, err := disposableMySQL(t).Workspace("trades")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			checkFlexRetry(t, db, variant)
		})
	}
}
func checkFlexRetry(t *testing.T, db *sql.DB, variant string) {
	app := flexApp(db, variant != "migrate")
	s := app.ingest()
	if variant == "migrate" {
		t.Setenv("IBKR_FLEX_TOKEN", "77123456")
		t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "610002")
		t.Setenv("IBKR_FLEX_NAV_CURRENCY", "USD")
	} else {
		flexEditOK(t, s, "PUT", "0", `{"token":"77123456","navQueryId":"610002","navCurrency":"USD"}`)
	}
	const target = "2025-09-09"
	calls := 0
	account, currency, through := "A", "USD", "2025-09-08"
	var first string
	s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		calls++
		first = from.Format(time.DateOnly)
		if calls == 2 && variant == "rotate" && c.Token != "88990011" {
			t.Error("did not rotate token")
		}
		var checkpoint string
		if err := db.QueryRowContext(ctx, "SELECT payload FROM ibkr_refresh WHERE id=1").Scan(&checkpoint); err != nil || !strings.Contains(checkpoint, "scopeKeys") || !strings.Contains(checkpoint, first) || strings.Contains(checkpoint, c.QueryID) || strings.Contains(checkpoint, c.Token) {
			t.Error("unsafe or missing checkpoint before download", err)
		}
		statement := func(id string) string {
			return flexStatement(id, first, to.Format(time.DateOnly), `<AccountInformation currency="`+currency+`"/>`+flexNAV(through, "1450"))
		}
		if calls == 2 && variant == "extra" {
			return flexDocument(statement("A"), statement("B")), nil
		}
		return flexDocument(statement(account)), nil
	}
	old := startFlexRefresh(t, s, target, "", "")
	if calls != 1 || first != "2025-08-11" || old.Status != "partial" || !slices.Equal(old.ConfiguredKinds, []string{"nav"}) {
		t.Fatal("initial download", calls, first, old)
	}
	var oldStage ingestion.RefreshStage
	for _, stage := range old.Stages {
		if stage.Kind == "nav" {
			oldStage = stage
		}
	}
	if len(oldStage.Receipts) != 1 || oldStage.Receipts[0].Account != "A" || oldStage.Through != through || oldStage.BatchThrough != "" {
		t.Fatal(oldStage)
	}
	through = target
	switch variant {
	case "account":
		account = "B"
	case "currency":
		currency = "EUR"
	case "query":
		flexEditOK(t, s, "PUT", "1", `{"navQueryId":"620002"}`)
	case "removed":
		flexEditOK(t, s, "PUT", "1", `{"navQueryId":"","queryId":"610001"}`)
	case "fallback":
		flexEditOK(t, s, "PUT", "1", `{"navCurrency":"CAD"}`)
	case "rotate":
		flexEditOK(t, s, "PUT", "1", `{"token":"88990011"}`)
	case "migrate":
		flexEditOK(t, s, "POST", "0", "")
	case "unknown":
		if _, err := db.Exec("UPDATE ibkr_refresh SET payload=json_remove(payload, '$.scopeKeys')"); err != nil {
			t.Fatal(err)
		}
	case "missing-key":
		t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
	}
	if calls != 1 {
		t.Fatal("edit triggered download")
	}
	// Drop the service object. Neither session state nor in-memory scope may
	// be needed to validate an older run.
	restarted := flexApp(db, variant != "migrate")
	restarted.ingest().FetchReport = s.FetchReport
	app, s = restarted, restarted.ingest()
	job := startFlexRefresh(t, s, "", old.ID, "nav")
	var stage ingestion.RefreshStage
	for _, item := range job.Stages {
		if item.Kind == "nav" {
			stage = item
		}
	}
	if job.ID != old.ID || job.Attempt != 2 || job.Target != target || stage.From != oldStage.From || !slices.Equal(job.ConfiguredKinds, old.ConfiguredKinds) {
		t.Fatal(job)
	}
	switch variant {
	case "rotate", "migrate":
		if calls != 2 || job.Status != "completed" || stage.Status != "done" || stage.Through != target || stage.Count != 1 {
			t.Fatal(calls, job, stage)
		}
		next := startFlexRefresh(t, s, target, "", "")
		if next.ID == job.ID || first != "2025-09-03" {
			t.Fatal("expected seven-day overlap", first)
		}
	default:
		want, reason := 1, "scope"
		if variant == "missing-key" {
			reason = "connection"
		}
		if variant == "account" || variant == "currency" || variant == "extra" {
			want = 2
		}
		if calls != want || job.Status != "paused" || stage.PauseReason != reason || stage.Status != "paused" || stage.Through != oldStage.Through || !slices.Equal(stage.Receipts, oldStage.Receipts) {
			t.Fatal(calls, stage)
		}
		checkRowCount(t, db, "ibkr_daily_nav", 1)
		if variant == "account" || variant == "query" || variant == "fallback" {
			next := startFlexRefresh(t, s, target, "", "")
			if next.Status != "completed" || next.ID == job.ID || first != "2025-08-11" {
				t.Fatal("inherited changed scope", first, next)
			}
		}
	}
	for _, path := range []string{refreshPath, "/api/ibkr/runs"} {
		w := flexAPI(app, "GET", path, "")
		if w.Code != 200 || strings.Contains(w.Body.String(), "scopeKeys") || strings.Contains(w.Body.String(), "610002") || strings.Contains(w.Body.String(), "77123456") {
			t.Fatal("unsafe history", path, w.Code)
		}
	}
	var original ingestion.Refresh
	var payload string
	if err := db.QueryRow("SELECT payload FROM ibkr_sync_attempts WHERE run_id=? AND attempt=1", old.ID).Scan(&payload); err != nil || json.Unmarshal([]byte(payload), &original) != nil || original.Status != "partial" || !strings.Contains(payload, "scopeKeys") {
		t.Fatal("original attempt changed", err)
	}
}
func TestFlexConfiguredProgress(t *testing.T) {
	testFlexKey(t)
	ctx := context.Background()
	for _, member := range []bool{true, false} {
		t.Run(fmt.Sprintf("member=%v", member), func(t *testing.T) {
			app := flexApp(flexDB(t), member)
			s := app.ingest()
			var calls []string
			s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
				calls = append(calls, c.QueryID)
				return flexSample(ctx, c, from, to)
			}
			if w := flexAPI(app, "POST", refreshPath, ""); w.Code != 503 || len(calls) != 0 {
				t.Fatal("started without config", w.Code)
			}
			checkRowCount(t, app.db, "ibkr_sync_attempts", 0)
			flexEditOK(t, s, "PUT", "0", `{"token":"4444","queryId":"610001"}`)
			first := startFlexRefresh(t, s, "2025-09-09", "", "")
			if first.Status != "completed" || !slices.Equal(first.ConfiguredKinds, []string{"trades"}) || len(first.Stages) != map[bool]int{true: 1, false: 4}[member] || len(calls) != 1 {
				t.Fatal(first)
			}
			flexEditOK(t, s, "PUT", "1", `{"navQueryId":"610002"}`)
			if member {
				if _, err := s.StartIBKRRefreshSelection(ctx, false, true, first.ID, "nav", s.FetchReport); err == nil {
					t.Fatal("member retried a skipped phase")
				}
			} else {
				// Retry a historical ID after a newer run has replaced the latest row.
				latest := startFlexRefresh(t, s, "2025-09-10", "", "")
				calls = nil
				second := startFlexRefresh(t, s, "", first.ID, "nav")
				if latest.ID == first.ID || second.ID != first.ID || second.Status != "completed" || second.Attempt != 2 || len(second.ConfiguredKinds) != 2 || !slices.Equal(calls, []string{"610002"}) {
					t.Fatal("unexpected retry", second, calls)
				}
			}
			var history []struct{ Result ingestion.Refresh }
			w := flexAPI(app, "GET", "/api/ibkr/runs", "")
			if json.Unmarshal(w.Body.Bytes(), &history) != nil || len(history) == 0 || len(history[len(history)-1].Result.ConfiguredKinds) != 1 {
				t.Fatal("changed denominator", w.Body)
			}
		})
	}
}
func TestFlexPartialConfiguredStages(t *testing.T) {
	testFlexKey(t)
	for _, member := range []bool{true, false} {
		app := flexApp(flexDB(t), member)
		s := app.ingest()
		flexEditOK(t, s, "PUT", "0", `{"token":"4444","queryId":"610001","navQueryId":"610002","navCurrency":"USD"}`)
		s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
			if c.QueryID == "610002" {
				return flexDocument(flexStatement("C", from.Format(time.DateOnly), to.Format(time.DateOnly), "<Trades/>")), nil
			}
			return flexSample(ctx, c, from, to)
		}
		first := startFlexRefresh(t, s, "2025-09-09", "", "")
		if first.Status != "partial" || len(first.ConfiguredKinds) != 2 || first.Stages[0].Status != "done" || first.Stages[1].Status != "failed" {
			t.Fatal(first)
		}
		flexEditOK(t, s, "PUT", "1", `{"navQueryId":""}`)
		second := startFlexRefresh(t, s, "", first.ID, "nav")
		if second.Status != "paused" || len(second.ConfiguredKinds) != 2 || second.Stages[1].PauseReason != "scope" {
			t.Fatal(second)
		}
	}
}

func TestFlexBatchCheckpointRollback(t *testing.T) {
	testFlexKey(t)
	for kind, table := range map[string]string{"trades": "ibkr_trade_backfill", "nav": "ibkr_daily_nav", "cash": "ibkr_cash_flow_periods", "positions": "pmcc_position_days"} {
		t.Run(kind, func(t *testing.T) {
			db := flexDB(t)
			s := (&service{db: db, member: true, intake: ingestion.NewPersonal(db, "personal-test")}).ingest()
			flexEditOK(t, s, "PUT", "0", flexAll)
			// Simulate a failure writing the history row after the business and latest
			// progress writes, but before commit. No earlier receipt may be invented.
			_, err := db.Exec(`CREATE TRIGGER fail_receipt BEFORE UPDATE ON ibkr_sync_attempts
 WHEN NEW.kind='refresh' AND json_extract(NEW.payload, '$.stages[0].through') IS NOT NULL
 BEGIN SELECT RAISE(ABORT,'failed to save receipt'); END`)
			if err != nil {
				t.Fatal(err)
			}
			job := &ingestion.Refresh{Target: "2025-09-09", Status: "running", Stages: []ingestion.RefreshStage{{Kind: kind, Status: "pending"}}}
			s.RunIBKRRefresh(job, flexSample)
			saved := awaitFlexRefresh(t, s)
			stage := saved.Stages[0]
			if saved.Status != "partial" || stage.Status != "failed" || stage.Through != "" || stage.BatchThrough != "" || len(stage.Receipts) != 0 || stage.Result != nil || stage.Count != 0 {
				t.Fatal(saved)
			}
			checkRowCount(t, db, table, 0)
			checkRowCount(t, db, "ibkr_sync_status", 0)
			checkRowCount(t, db, "ibkr_import_history", 0)
			checkRowCount(t, db, "ibkr_sync_attempts WHERE json_extract(payload,'$.status')='partial'", 1)
			if _, err := db.Exec("DROP TRIGGER fail_receipt"); err != nil {
				t.Fatal(err)
			}
			s.FetchReport = flexSample
			retried := startFlexRefresh(t, s, "", saved.ID, kind)
			if retried.Status != "completed" || len(retried.Stages[0].Receipts) != 1 || retried.Stages[0].Through != job.Target {
				t.Fatal(retried)
			}
			checkRowCount(t, db, table, 1)
		})
	}
}

// A manual import of an older day does not move the same query's incremental
// cursor backwards. Neither the upload time nor another query proves coverage.
func TestFlexHistoricalReimportKeepsLatestDate(t *testing.T) {
	testFlexKey(t)
	app := flexApp(flexDB(t), true)
	s := app.ingest()
	flexEditOK(t, s, "PUT", "0", `{"token":"77123456","navQueryId":"610002","cashFlowQueryId":"610003"}`)
	s.FetchReport = flexSample
	for _, path := range []string{navSyncPath, cashSyncPath} {
		for _, day := range []string{flexDay, `{"from":"2024-04-12","to":"2024-04-12"}`} {
			if w := flexAPI(app, "POST", path, day); w.Code != 200 {
				t.Fatal(path, w.Code, w.Body)
			}
		}
	}
	job := startFlexRefresh(t, s, "2025-09-10", "", "")
	if job.Status != "completed" || len(job.Stages) != 2 {
		t.Fatal(job)
	}
	for _, stage := range job.Stages {
		if stage.From != "2025-09-03" {
			t.Errorf("%s: expected 7 days of overlap, got %s", stage.Kind, stage.From)
		}
	}
}

func TestFlexRestartUnavailable(t *testing.T) {
	for _, scenario := range []string{"member-key", "member-query", "admin-storage"} {
		t.Run(scenario, func(t *testing.T) {
			testFlexKey(t)
			member := strings.HasPrefix(scenario, "member-")
			db := flexDB(t)
			s := flexApp(db, member).ingest()
			flexEditOK(t, s, "PUT", "0", `{"token":"77123456","navQueryId":"610002"}`)
			ctx := context.Background()
			job, err := s.PlanIBKRRefresh(ctx, "2025-09-09")
			if err != nil {
				t.Fatal(err)
			}
			if err = s.SaveIBKRRefresh(ctx, job); err != nil {
				t.Fatal(err)
			}
			want := "connection"
			switch scenario {
			case "member-key":
				t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
			case "member-query":
				flexEditOK(t, s, "PUT", "1", `{"navQueryId":"920002"}`)
				want = "scope"
			case "admin-storage":
				t.Setenv("IBKR_FLEX_TOKEN", "111222")
				t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "610002")
				if _, err = db.Exec("ALTER TABLE ibkr_flex_config RENAME TO unavailable_config"); err != nil {
					t.Fatal(err)
				}
			}
			restarted := flexApp(db, member).ingest()
			restarted.FetchReport = func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
				t.Error("unexpected download during restart")
				return nil, fmt.Errorf("unexpected download")
			}
			if member {
				err = restarted.CloseInterruptedMemberRuns()
			} else {
				err = restarted.Recover()
			}
			if err != nil {
				t.Fatal(err)
			}
			paused := awaitFlexRefresh(t, restarted)
			if paused.ID != job.ID || paused.Status != "paused" || paused.Attempt != 1 {
				t.Fatal(paused)
			}
			for _, stage := range paused.Stages {
				if stage.Kind == "nav" && (stage.Status != "paused" || stage.PauseReason != want) {
					t.Fatal(stage)
				}
			}
			checkRowCount(t, db, "ibkr_sync_attempts WHERE json_extract(payload,'$.status')='paused'", 1)
		})
	}
}

func TestFlexPendingDatesSurviveRestart(t *testing.T) {
	testFlexKey(t)
	ctx := context.Background()
	const target = "2025-09-09"
	s := flexApp(flexDB(t), true).ingest()
	flexEditOK(t, s, "PUT", "0", flexAll)
	var snapshot *ingestion.Refresh
	s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		if snapshot == nil {
			var err error
			snapshot, err = s.ReadIBKRRefresh(ctx)
			if err != nil || snapshot == nil {
				t.Error("no durable plan at first download", err)
			}
		}
		return flexSample(ctx, c, from, to)
	}
	startFlexRefresh(t, s, target, "", "")
	if snapshot == nil || len(snapshot.Stages) != 4 {
		t.Fatal("missing initial checkpoint")
	}
	for _, stage := range snapshot.Stages {
		from := "2025-08-11"
		if stage.Kind == "positions" {
			from = target
		}
		if stage.RequestTo != target || stage.From != from {
			t.Fatalf("unplanned request before first download: %+v", stage)
		}
	}

	// Restore the first checkpoint and add a more recent, independent receipt.
	// The interrupted attempt must keep its original dates.
	app := flexApp(flexDB(t), true)
	restarted := app.ingest()
	flexEditOK(t, restarted, "PUT", "0", flexAll)
	if err := restarted.SaveIBKRRefresh(ctx, snapshot); err != nil {
		t.Fatal(err)
	}
	if err := restarted.CloseInterruptedMemberRuns(); err != nil {
		t.Fatal(err)
	}
	restarted.FetchReport = flexSample
	if w := flexAPI(app, "POST", navSyncPath, flexDay); w.Code != 200 {
		t.Fatal(w.Body)
	}
	restarted.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		if c.QueryID != "610002" || from.Format(time.DateOnly) != "2025-08-11" || to.Format(time.DateOnly) != target {
			t.Error("pending stage was replanned after restart", from, to)
		}
		return flexSample(ctx, c, from, to)
	}
	job := startFlexRefresh(t, restarted, "", snapshot.ID, "nav")
	if job.Attempt != 2 || job.Status != "paused" || job.Stages[1].Status != "done" {
		t.Fatal(job)
	}
}
