package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
)

func TestFlexAdminRecovery(t *testing.T) {
	testFlexKey(t)
	for _, name := range []string{"TOKEN", "QUERY_ID", "NAV_QUERY_ID", "CASH_FLOW_QUERY_ID", "NAV_CURRENCY"} {
		t.Setenv("IBKR_FLEX_"+name, map[string]string{"TOKEN": "77123456", "QUERY_ID": "610001", "NAV_QUERY_ID": "610002", "CASH_FLOW_QUERY_ID": "610003", "NAV_CURRENCY": "USD"}[name])
	}
	for _, variant := range []string{"migrate", "missing", "changed", "unknown"} {
		t.Run(variant, func(t *testing.T) {
			ctx := context.Background()
			db := flexDB(t)
			original := newAdminService(db).ingest()
			dates := calendar.Range{From: "2025-09-08", To: "2025-09-09"}
			old := calendar.Range{From: "2025-09-05", To: "2025-09-05"}
			tk := original.TradeArchiveKey(ctx)
			nk := fmt.Sprintf("%x", sha256.Sum256([]byte("610002\x00USD")))
			if variant == "unknown" {
				tk, nk = "", ""
			}
			trade := &ingestion.TradeBackfill{Status: "running", ConfigKey: tk, Batches: []ingestion.TradeBackfillBatch{{Range: old, Status: "done", Accounts: []string{"C"}}, {Range: dates, Status: "pending"}}}
			trade.Begin()
			if err := original.SaveTradeBackfillBatch(ctx, trade, nil, nil); err != nil {
				t.Fatal(err)
			}
			nav := &ingestion.NAVBackfill{Status: "running", Batches: []ingestion.NAVBackfillBatch{{Range: old, Status: "done", Snapshots: 12}, {Range: dates, Status: "pending"}}}
			nav.Begin()
			raw, err := json.Marshal(nav)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := db.Exec("INSERT INTO ibkr_nav_backfill(id,payload,config_key) VALUES (1,?,?)", string(raw), nk); err != nil {
				t.Fatal(err)
			}
			job, err := original.PlanIBKRRefresh(ctx, dates.To)
			if err != nil {
				t.Fatal(err)
			}
			job.Stages[0].Status = "done"
			job.Stages[1].Status = "done"
			job.Stages[2].From = dates.From
			if err = original.SaveIBKRRefresh(ctx, job); err != nil {
				t.Fatal(err)
			}
			if variant == "unknown" {
				if _, err = db.Exec("UPDATE ibkr_refresh SET payload=json_remove(payload,'$.scopeKeys')"); err != nil {
					t.Fatal(err)
				}
			}
			flexEditOK(t, original, "POST", "0", "")
			t.Setenv("IBKR_FLEX_TOKEN", "99999999")
			if variant == "missing" {
				t.Setenv("HUIKAN_FLEX_KEY_FILE", "")
			}
			if variant == "changed" {
				flexEditOK(t, original, "PUT", "1", `{"queryId":"77","navQueryId":"78","cashFlowQueryId":"79"}`)
			}
			s := newAdminService(db).ingest()
			seen := make(chan string, 10)
			gate := make(chan struct{})
			s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
				if c.Token != "77123456" || from.Format(time.DateOnly) != dates.From || to.Format(time.DateOnly) != dates.To {
					t.Error("incorrect recovery scope")
				}
				seen <- c.QueryID
				select {
				case <-gate:
				case <-ctx.Done():
					return nil, ctx.Err()
				}
				return flexSample(ctx, c, from, to)
			}
			if err = s.Recover(); err != nil {
				t.Fatal(err)
			}
			want := "paused"
			if variant == "migrate" {
				want = "completed"
				ids := map[string]bool{}
				for range 3 {
					select {
					case id := <-seen:
						ids[id] = true
					case <-time.After(4 * time.Second):
						close(gate)
						t.Fatal("recovery stuck", ids)
					}
				}
				if len(ids) != 3 {
					t.Fatal(ids)
				}
				app := &service{db: db, intake: s}
				for _, path := range []string{"/api/import/ibkr/backfill", "/api/ibkr/nav/backfill", refreshPath} {
					if w := flexAPI(app, "POST", path, ""); w.Code != 202 || !strings.Contains(w.Body.String(), `"attempt":1`) {
						t.Fatal("job not reused", path, w.Code, w.Body)
					}
				}
				for _, method := range []string{"POST", "PUT", "DELETE"} {
					body := ""
					if method == "PUT" {
						body = flexAll
					}
					if w := configRequest(s, method, "1", body); w.Code != 409 || !strings.Contains(w.Body.String(), "正在同步") {
						t.Fatal(method, w.Code, w.Body)
					}
				}
			}
			close(gate)
			saved := awaitFlexRefresh(t, s)
			if saved.Status != want || saved.Stages[0].Status != "done" || saved.Stages[1].Status != "done" {
				t.Fatal("refresh recovery", saved)
			}
			for deadline := time.Now().Add(5 * time.Second); ; {
				tr, e1 := s.ReadTradeBackfill(ctx)
				n, e2 := s.ReadNAVBackfill(ctx)
				if e1 != nil || e2 != nil {
					t.Fatal(e1, e2)
				}
				if tr.Status == want && n.Status == want {
					if tr.ID != trade.ID || n.ID != nav.ID || n.Batches[0].Snapshots != 12 || len(seen) != 0 {
						t.Fatal("replaced checkpoint or downloaded again")
					}
					break
				}
				if time.Now().After(deadline) {
					t.Fatal(want, tr, n)
				}
				time.Sleep(3 * time.Millisecond)
			}
		})
	}
}

func TestFlexLegacyCutover(t *testing.T) {
	testFlexKey(t)
	t.Setenv("IBKR_FLEX_TOKEN", "77123456")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "610002")
	t.Setenv("IBKR_FLEX_NAV_CURRENCY", "USD")
	db := flexDB(t)
	calls := 0
	app := func() *service {
		a := newAdminService(db)
		a.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
			calls++
			if c.QueryID != "610002" || c.Token != "77123456" {
				t.Error("used deployment credential")
			}
			return flexSample(ctx, c, from, to)
		}
		return a
	}
	if w := flexAPI(app(), "POST", navSyncPath, flexDay); w.Code != 200 {
		t.Fatal(w.Body)
	}
	flexEditOK(t, app().ingest(), "POST", "0", "")
	t.Setenv("IBKR_FLEX_TOKEN", "77778888")
	t.Setenv("IBKR_FLEX_NAV_QUERY_ID", "99992222")
	if w := flexAPI(app(), "POST", navSyncPath, flexDay); w.Code != 200 {
		t.Fatal(w.Body)
	}
	if _, err := db.Exec("UPDATE ibkr_flex_config SET ciphertext=? WHERE id=1", []byte("invalid")); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"unavailable", "disconnected"} {
		a := app()
		if w := configRequest(a.ingest(), "GET", "", ""); !strings.Contains(w.Body.String(), state) {
			t.Fatal(state, w.Body)
		}
		if w := configRequest(a.ingest(), "POST", "0", ""); w.Code != 409 {
			t.Fatal(w.Code)
		}
		if w := flexAPI(a, "POST", navSyncPath, flexDay); w.Code != 503 {
			t.Fatal(w.Code)
		}
		if state == "unavailable" {
			flexEditOK(t, a.ingest(), "DELETE", "1", "")
		}
	}
	if calls != 2 {
		t.Fatal("unexpected broker requests", calls)
	}
	checkRowCount(t, db, "ibkr_daily_nav", 1)
}

func TestFlexRedaction(t *testing.T) {
	testFlexKey(t)
	const leak = "https://private.invalid/?t=77123456&q=610002"
	check := func(s string) {
		t.Helper()
		for _, bad := range []string{"77123456", "610002", "private.invalid", "scopeKeys"} {
			if strings.Contains(s, bad) {
				t.Fatal("sensitive information in output")
			}
		}
	}
	var logs bytes.Buffer
	original := log.Writer()
	log.SetOutput(&logs)
	defer log.SetOutput(original)
	for _, variant := range []string{"redirect", "reject", "timeout", "malformed", "reference"} {
		calls := 0
		client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Host != "broker.test" {
				t.Error("followed untrusted redirect")
			}
			response := &http.Response{StatusCode: 200, Header: http.Header{}}
			body := leak
			switch variant {
			case "redirect":
				response.StatusCode = 302
				response.Header.Set("Location", leak)
			case "reject":
				body = `<FlexStatementResponse><Status>Fail</Status><ErrorCode>1012</ErrorCode><ErrorMessage>77123456</ErrorMessage></FlexStatementResponse>`
			case "timeout":
				return nil, fmt.Errorf("%s: %w", leak, context.DeadlineExceeded)
			case "reference":
				body = `<FlexStatementResponse><Status>Success</Status><ReferenceCode>https://private.invalid</ReferenceCode></FlexStatementResponse>`
			}
			response.Body = io.NopCloser(strings.NewReader(body))
			return response, nil
		})}
		_, err := ingestion.FetchFlexReport(context.Background(), client, "https://broker.test/", ingestion.FlexCredentials{Token: "77123456", QueryID: "610002"}, time.Now(), time.Now(), 0)
		if err == nil || calls != 1 {
			t.Fatal(variant, calls)
		}
		check(err.Error())
	}
	app := newAdminService(flexDB(t))
	s := app.ingest()
	flexEditOK(t, s, "PUT", "0", `{"token":"77123456","navQueryId":"610002"}`)
	s.FetchReport = func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		return nil, errors.New(leak)
	}
	w := flexAPI(app, "POST", navSyncPath, flexDay)
	if w.Code != 502 {
		t.Fatal(w.Code)
	}
	check(w.Body.String())
	if w = flexAPI(app, "POST", refreshPath, ""); w.Code != 202 {
		t.Fatal(w.Code)
	}
	saved := awaitFlexRefresh(t, s)
	if saved.Status != "partial" {
		t.Fatal(saved)
	}
	// Explicit fetchers, including retry adapters, have the same redaction
	// boundary as an adapter installed on the service.
	if _, err := s.StartIBKRRefreshSelection(context.Background(), false, true, saved.ID, "nav", s.FetchReport); err != nil {
		t.Fatal(err)
	}
	if retry := awaitFlexRefresh(t, s); retry.Status != "partial" || retry.Attempt != 2 {
		t.Fatal(retry)
	}
	for _, path := range []string{refreshPath, "/api/ibkr/runs", "/api/ibkr/import-activity", flexConfigPath} {
		check(flexAPI(app, "GET", path, "").Body.String())
	}
	check(logs.String())
	for _, bad := range []string{"77123456", "610002", "private.invalid"} {
		checkRowCount(t, app.db, "ibkr_sync_attempts WHERE payload LIKE '%"+bad+"%'", 0)
	}
	flexEditOK(t, s, "DELETE", "1", "")
}

func TestFlexLatePositionsAndCashGap(t *testing.T) {
	testFlexKey(t)
	for _, member := range []bool{false, true} {
		app := flexApp(flexDB(t), member)
		s := app.ingest()
		flexEditOK(t, s, "PUT", "0", `{"token":"77123456","cashFlowQueryId":"610003","positionsQueryId":"610004","navCurrency":"USD"}`)
		s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
			if c.QueryID == "610004" {
				if to.Format(time.DateOnly) == "2025-09-09" {
					return nil, ingestion.ErrFlexUnavailable
				}
				return flexSample(ctx, c, from, to)
			}
			return flexDocument(flexStatement("C", "2025-09-07", "2025-09-08", flexCash("0"))), nil
		}
		job := startFlexRefresh(t, s, "2025-09-09", "", "")
		if job.Status != "partial" {
			t.Fatal(job)
		}
		for _, stage := range job.Stages {
			switch stage.Kind {
			case "positions":
				if stage.Through != "2025-09-08" || stage.Status != "failed" {
					t.Fatal(stage)
				}
			case "cash":
				if stage.Status != "failed" || stage.BatchThrough != "" {
					t.Fatal(stage)
				}
			}
		}
		checkRowCount(t, app.db, "pmcc_position_days WHERE report_date='2025-09-08'", 1)
		checkRowCount(t, app.db, "ibkr_cash_flow_periods", 0)
	}
}

func TestFlexBackfillVerificationNeedsCommit(t *testing.T) {
	for _, path := range []string{"/api/import/ibkr/backfill", "/api/ibkr/nav/backfill"} {
		t.Run(path, func(t *testing.T) {
			testFlexKey(t)
			app := newAdminService(flexDB(t))
			s := app.ingest()
			s.FetchReport = flexSample
			flexEditOK(t, s, "PUT", "0", flexAll)
			if _, err := app.db.Exec(`CREATE TRIGGER stop_history BEFORE UPDATE ON ibkr_sync_attempts
 WHEN NEW.kind IN ('nav-history','trade-history') AND json_extract(NEW.payload,'$.batches[0].status')='done'
 BEGIN SELECT RAISE(ABORT,'rollback first batch'); END`); err != nil {
				t.Fatal(err)
			}
			if w := flexAPI(app, "POST", path, ""); w.Code != 202 {
				t.Fatal(w.Code, w.Body)
			}
			for deadline := time.Now().Add(5 * time.Second); ; {
				// A harmless same-value edit can succeed only after the worker has
				// released its snapshot. It preserves any existing verification bit.
				w := configRequest(s, "PUT", "1", `{"navCurrency":"USD"}`)
				if w.Code == 204 {
					break
				}
				if w.Code != 409 || time.Now().After(deadline) {
					t.Fatal(w.Code, w.Body)
				}
				time.Sleep(2 * time.Millisecond)
			}
			if w := flexAPI(app, "GET", path, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"paused"`) || strings.Contains(w.Body.String(), `"status":"done"`) {
				t.Fatal(w.Code, w.Body)
			}
			checkRowCount(t, app.db, "ibkr_flex_config WHERE verified=0", 1)
			checkRowCount(t, app.db, "ibkr_daily_nav", 0)
			checkRowCount(t, app.db, "ibkr_trade_executions", 0)
		})
	}
}

func TestFlexNAVArchiveOverlap(t *testing.T) {
	testFlexKey(t)
	s := newAdminService(flexDB(t)).ingest()
	flexEditOK(t, s, "PUT", "0", `{"token":"77123456","navQueryId":"610002","navCurrency":"USD"}`)
	dates := calendar.Range{From: "2025-09-01", To: "2025-09-09"}
	key := fmt.Sprintf("%x", sha256.Sum256([]byte("610002\x00USD")))
	job := &ingestion.NAVBackfill{ConfigKey: key, Status: "running", Batches: []ingestion.NAVBackfillBatch{{Range: dates, Status: "pending"}}}
	job.Begin()
	committed := s.RunNAVBackfill(job, ingestion.FlexCredentials{Token: "77123456", QueryID: "610002"}, "USD", func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		return flexDocument(
			flexStatement("A", dates.From, dates.To, `<AccountInformation currency="USD"/>`+flexNAV(dates.To, "500")),
			flexStatement("B", dates.From, dates.To, `<AccountInformation currency="USD"/>`+flexNAV("2025-09-08", "100")+flexNAV("2025-09-01", "105")),
		), nil
	})
	if !committed || job.Batches[0].Last != "2025-09-09" || job.Batches[0].Through != "2025-09-08" {
		t.Fatal(job)
	}
	s.FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		build := func(id string) string {
			return flexStatement(id, from.Format(time.DateOnly), to.Format(time.DateOnly), `<AccountInformation currency="USD"/>`+flexNAV(to.Format(time.DateOnly), "177"))
		}
		return flexDocument(build("A"), build("B")), nil
	}
	for i, expected := range []string{"2025-09-02", "2025-08-12"} {
		if i == 1 {
			flexEditOK(t, s, "PUT", "1", `{"navQueryId":"610012"}`)
		}
		run := startFlexRefresh(t, s, "2025-09-10", "", "")
		if run.Status != "completed" || run.Stages[1].From != expected {
			t.Fatal(expected, run)
		}
	}
}
