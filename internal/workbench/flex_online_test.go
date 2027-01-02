package workbench

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/account"
	"huikan/internal/calendar"
	"huikan/internal/ingestion"
)

const (
	tradeSyncPath    = "/api/import/ibkr/sync"
	navSyncPath      = "/api/ibkr/nav/sync"
	cashSyncPath     = "/api/ibkr/cash-flow/sync"
	positionSyncPath = "/api/pmcc/positions/sync"
	refreshPath      = "/api/ibkr/refresh"
	flexAll          = `{"token":"77123456","queryId":"610001","navQueryId":"610002","cashFlowQueryId":"610003","positionsQueryId":"610004","navCurrency":"USD"}`
	flexDay          = `{"from":"2025-09-09","to":"2025-09-09"}`
)

func flexDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openDatabase(filepath.Join(t.TempDir(), "business.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
func flexApp(db *sql.DB, member bool) *service {
	if !member {
		return newAdminService(db)
	}
	return &service{db: db, member: true, intake: ingestion.NewPersonal(db, strings.Repeat("a", 32))}
}
func flexEditOK(t *testing.T, s *ingestion.Service, method, rev, body string) {
	t.Helper()
	if w := configRequest(s, method, rev, body); w.Code != 204 {
		t.Fatalf("%s: %d %s", method, w.Code, w.Body.String())
	}
}
func flexAPI(s *service, method, path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if method == "POST" {
		r.Header.Set("X-IBKR-Import", "1")
	}
	w := httptest.NewRecorder()
	s.handleAPI(w, r)
	return w
}

func flexDocument(statements ...string) []byte {
	return []byte("<FlexQueryResponse><FlexStatements>" + strings.Join(statements, "") + "</FlexStatements></FlexQueryResponse>")
}
func flexStatement(id, from, to, section string) string {
	return fmt.Sprintf(`<FlexStatement accountId="%s" fromDate="%s" toDate="%s">%s</FlexStatement>`, id, from, to, section)
}
func flexNAV(day, total string) string {
	return fmt.Sprintf(`<EquitySummaryInBase><EquitySummaryByReportDateInBase reportDate="%s" total="%s"/></EquitySummaryInBase>`, day, total)
}
func flexCash(net string) string {
	return `<ChangeInNAV depositsWithdrawals="` + net + `"/><CashTransactions/>`
}
func flexSample(_ context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
	first, end := from.Format(time.DateOnly), to.Format(time.DateOnly)
	section := map[string]string{"610001": "<Trades/>", "610002": flexNAV(end, "1000"), "610003": flexCash("0"), "610004": "<OpenPositions/>"}[c.QueryID]
	if section == "" {
		return nil, fmt.Errorf("unexpected query")
	}
	return flexDocument(flexStatement("C", first, end, `<AccountInformation currency="USD"/>`+section)), nil
}
func checkRowCount(t *testing.T, db *sql.DB, query string, count int) {
	t.Helper()
	var got int
	if err := db.QueryRow("SELECT COUNT(*) FROM " + query).Scan(&got); err != nil || got != count {
		t.Fatal(query, got, count, err)
	}
}

func TestFlexOnlineDates(t *testing.T) {
	testFlexKey(t)
	for _, member := range []bool{true, false} {
		t.Run(fmt.Sprint("member=", member), func(t *testing.T) {
			app := flexApp(flexDB(t), member)
			var calls int
			app.ingest().FetchReport = func(ctx context.Context, c ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
				calls++
				if c.Token != "77123456" {
					t.Error("wrong token")
				}
				return flexSample(ctx, c, from, to)
			}
			if w := flexAPI(app, "POST", navSyncPath, flexDay); w.Code != 503 {
				t.Fatal(w.Code)
			}
			flexEditOK(t, app.ingest(), "PUT", "0", flexAll)
			for _, path := range []string{tradeSyncPath, navSyncPath, cashSyncPath, positionSyncPath} {
				before := calls
				for _, body := range []string{`{"from":"2024-09-09","to":"2025-09-09"}`, `{"from":"2025-09-10","to":"2025-09-09"}`, `{"from":"2025-02-29","to":"2025-09-09"}`, `{"from":"2025-09-09","to":"2025-09-09","account":"X"}`} {
					if w := flexAPI(app, "POST", path, body); w.Code != 400 || calls != before {
						t.Fatal(path, w.Code, w.Body)
					}
				}
				if w := flexAPI(app, "POST", path, `{"from":"2024-09-10","to":"2025-09-09"}`); w.Code != 200 || calls != before+1 {
					t.Fatal(path, w.Code, w.Body)
				}
			}
			if w := flexAPI(app, "POST", positionSyncPath, `{"from":"2099-09-09","to":"2099-09-09"}`); w.Code != 400 || calls != 4 {
				t.Fatal(w.Code)
			}
			state := configRequest(app.ingest(), "GET", "", "").Body.String()
			if strings.Count(state, `"verified":true`) != 4 {
				t.Fatal(state)
			}
			flexEditOK(t, app.ingest(), "PUT", "1", `{"token":"50001"}`)
			if strings.Contains(configRequest(app.ingest(), "GET", "", "").Body.String(), `"verified":true`) {
				t.Fatal("retained verification after rotation")
			}
		})
	}
}
func TestFlexTradeStatementValidation(t *testing.T) {
	testFlexKey(t)
	app := flexApp(flexDB(t), true)
	s := app.ingest()
	flexEditOK(t, s, "PUT", "0", `{"token":"8","queryId":"610001"}`)
	ctx := context.Background()
	day := "2025-09-09"
	var report []byte
	s.FetchReport = func(_ context.Context, _ ingestion.FlexCredentials, _, _ time.Time) ([]byte, error) {
		return report, nil
	}
	request := calendar.Range{From: day, To: day}
	valid := flexStatement("C", day, day, "<Trades/>")
	for _, bad := range []string{flexStatement("C", day, day, flexNAV(day, "1")), flexStatement("", day, day, "<Trades/>"), flexStatement("C", "2025-09-10", day, "<Trades/>"), flexStatement("C", day, day, `<Trades><Trade assetCategory="OPT" currency="USD"/></Trades>`), flexStatement("C", day, day, `<Trades><Trade assetCategory="OPT" levelOfDetail="EXECUTION" currency="USD" tradeID="bad"/></Trades>`), valid + flexStatement("D", day, day, "")} {
		report = flexDocument(bad)
		if w := flexAPI(app, "POST", tradeSyncPath, flexDay); w.Code != 502 {
			t.Fatal(w.Code, w.Body)
		}
		if _, _, _, err := ingestion.ParseTradeBackfillBatch(report, request); err == nil {
			t.Fatal("invalid history batch")
		}
		job := &ingestion.Refresh{Target: day, Status: "running", Stages: []ingestion.RefreshStage{{Kind: "trades", Status: "pending", From: day}}}
		s.RunIBKRRefresh(job, s.FetchReport)
		if job.Status != "partial" || job.Stages[0].Status != "failed" || job.Stages[0].Through != "" {
			t.Fatalf("bad report advanced: %+v", job)
		}
	}
	for _, table := range []string{"ibkr_trade_executions", "ibkr_sync_status", "ibkr_trade_backfill", "ibkr_import_history"} {
		checkRowCount(t, app.db, table, 0)
	}
	checkRowCount(t, app.db, "ibkr_sync_attempts WHERE kind='trades' AND json_extract(payload,'$.status')='failed'", 6)
	report = flexDocument(valid)
	if w := flexAPI(app, "POST", tradeSyncPath, flexDay); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	previous := flexAPI(app, "GET", tradeSyncPath+"/status", "").Body.String()
	if !strings.Contains(previous, day) {
		t.Fatal(previous)
	}
	report = flexDocument(flexStatement("C", day, day, ""))
	if w := flexAPI(app, "POST", tradeSyncPath, flexDay); w.Code != 502 || previous != flexAPI(app, "GET", tradeSyncPath+"/status", "").Body.String() {
		t.Fatal("replaced successful status")
	}
	report = flexDocument(valid)
	job := &ingestion.Refresh{Target: day, Status: "running", Stages: []ingestion.RefreshStage{{Kind: "trades", Status: "pending", From: day}}}
	s.RunIBKRRefresh(job, s.FetchReport)
	archive, err := s.ReadTradeBackfill(ctx)
	if job.Status != "completed" || job.Stages[0].Count != 0 || err != nil || archive == nil || len(archive.Incremental) != 1 {
		t.Fatal(job, archive, err)
	}
}

func TestFlexCashZeroCannotEraseOtherCurrency(t *testing.T) {
	testFlexKey(t)
	db := flexDB(t)
	app := newAdminService(db)
	flexEditOK(t, app.ingest(), "PUT", "0", flexAll)
	ctx := context.Background()
	const start, end = "2025-09-08", "2025-09-09"
	if err := account.SaveNAV(ctx, db, []account.NAVPoint{{Account: "C", Currency: "USD", Date: start, NAV: 1000}, {Account: "C", Currency: "USD", Date: end, NAV: 1500}}); err != nil {
		t.Fatal(err)
	}
	if _, err := account.SaveCashFlow(ctx, db, []account.CashFlowPeriod{{AccountCurrency: account.AccountCurrency{Account: "C", Currency: "USD"}, Range: calendar.Range{From: start, To: end}, Days: []account.CashFlowDay{{Date: end, Deposits: 500}}}}); err != nil {
		t.Fatal(err)
	}
	var report []byte
	app.ingest().FetchReport = func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		return report, nil
	}
	for _, path := range []string{cashSyncPath, navSyncPath} {
		section := flexCash("0")
		if path == navSyncPath {
			section = flexNAV(end, "42")
		}
		stmt := func(id, ccy string) string {
			return strings.Replace(flexStatement(id, end, end, section), "<FlexStatement ", `<FlexStatement baseCurrency="`+ccy+`" `, 1)
		}
		for _, statements := range []string{
			stmt("D", "EUR") + stmt("E", ""),
			stmt("D", "") + stmt("E", ""),
			stmt("D", "EUR") + stmt("E", "?"),
			stmt("D", "EUR") + strings.Replace(stmt("E", "EUR"), section, `<AccountInformation currency="USD"/>`+section, 1),
			stmt("D", "EUR") + strings.Replace(stmt("E", "EUR"), section, "", 1),
			stmt("D", "EUR") + strings.ReplaceAll(stmt("E", "EUR"), end, "2024-01-01"),
			strings.Replace(stmt("D", ""), section, `<AccountInformation currency="USD"/><AccountInformation currency="EUR"/>`+section, 1),
			strings.Replace(stmt("D", ""), section, `<AccountInformation accountId="E" currency="USD"/>`+section, 1),
		} {
			report = flexDocument(statements)
			if w := flexAPI(app, "POST", path, flexDay); w.Code != 502 {
				t.Fatal(path, w.Code, w.Body)
			}
		}
		table := "ibkr_daily_nav"
		if path == cashSyncPath {
			table = "ibkr_cash_flow_periods"
		}
		checkRowCount(t, db, table+" WHERE account IN ('D','E')", 0)
		report = flexDocument(stmt("C", "EUR"), stmt("D", "CAD"))
		if w := flexAPI(app, "POST", path, flexDay); w.Code != 200 {
			t.Fatal(path, w.Code, w.Body)
		}
		report = flexDocument(stmt("E", ""))
		if w := flexAPI(app, "POST", path, flexDay); w.Code != 200 {
			t.Fatal(path, w.Code, w.Body)
		}
		checkRowCount(t, db, table+" WHERE (account='C' AND currency='EUR') OR (account='D' AND currency='CAD') OR (account='E' AND currency='USD')", 3)
	}
	points, err := account.ReadAdjustedNAV(ctx, db, "C", "USD")
	if err != nil || len(points) != 2 || points[1].Deposits != 500 || points[1].Principal != 1500 || points[1].Profit != 0 {
		t.Fatal(points, err)
	}
	checkRowCount(t, db, "ibkr_cash_flow_periods WHERE account='C' AND currency='USD' AND first_day='2025-09-08' AND last_day='2025-09-09'", 1)
}

func TestFlexTradeReimportAfterUpload(t *testing.T) {
	testFlexKey(t)
	for _, member := range []bool{false, true} {
		app := flexApp(flexDB(t), member)
		flexEditOK(t, app.ingest(), "PUT", "0", flexAll)
		const attrs = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20251017" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
		const open = `<Trade` + attrs + ` tradeID="1" dateTime="20250909;110000" buySell="BUY" openCloseIndicator="O" quantity="2" tradePrice="2" ibCommission="-2"/>`
		const closeTrade = `<Trade` + attrs + ` tradeID="2" dateTime="20250909;120000" buySell="SELL" openCloseIndicator="C" quantity="-1" tradePrice="3" ibCommission="-1"/>`
		report := flexDocument(flexStatement("C", "2025-09-09", "2025-09-09", "<Trades>"+open+closeTrade+"</Trades>"))
		app.ingest().FetchReport = func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
			return report, nil
		}
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		part, err := form.CreateFormFile("files", "test.xml")
		if err != nil {
			t.Fatal(err)
		}
		part.Write(report)
		form.Close()
		r := httptest.NewRequest("POST", "/api/import/ibkr", &body)
		r.Header.Set("Content-Type", form.FormDataContentType())
		r.Header.Set("X-IBKR-Import", "1")
		response := httptest.NewRecorder()
		app.handleAPI(response, r)
		if response.Code != 200 {
			t.Fatal(response.Body)
		}
		var result ingestion.ImportResult
		w := flexAPI(app, "POST", tradeSyncPath, flexDay)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Duplicates != 1 {
			t.Fatal(w.Code, w.Body)
		}
		report = bytes.Replace(report, []byte(`tradePrice="2"`), []byte(`tradePrice="5"`), 1)
		w = flexAPI(app, "POST", tradeSyncPath, flexDay)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || len(result.Conflicts) != 1 {
			t.Fatal(w.Code, w.Body)
		}
	}
}
