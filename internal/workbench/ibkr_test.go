package workbench

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/ingestion"
	"huikan/internal/query"
)

func TestIBKRBatchImport(t *testing.T) {
	t.Run("review same closing", func(t *testing.T) { checkReviewLotUpgrade(t, 2, false) })
	t.Run("review corrected date", func(t *testing.T) { checkReviewLotUpgrade(t, 2, true) })
	t.Run("review retain group", func(t *testing.T) { checkReviewLotUpgrade(t, 3, true) })
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkIBKRBatchImport(t, db)
}

func checkIBKRBatchImport(t *testing.T, db *sql.DB) {
	app := &service{db: db}

	report := func(rows string) string {
		return `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123"><Trades>` +
			rows + `</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`
	}
	const fields = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20240119" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
	open := `<Trade` + fields + ` tradeID="1" dateTime="20240102;110000" buySell="BUY" openCloseIndicator="O" quantity="3" tradePrice="2" ibCommission="-3"/>`
	close := `<Trade` + fields + ` tradeID="2" dateTime="20240103;110000" buySell="SELL" openCloseIndicator="C" quantity="-2" tradePrice="3" ibCommission="-1" taxes="-0.2"/>`
	earlier := `<Trade` + fields + ` tradeID="3" dateTime="20240101;110000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="1" ibCommission="-1"/>`
	uploadWithPreview := func(preview bool, files ...string) *httptest.ResponseRecorder {
		t.Helper()
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		for _, file := range files {
			part, err := form.CreateFormFile("files", "trades.xml")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := part.Write([]byte(file)); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		request := httptest.NewRequest(http.MethodPost, "/api/import/ibkr", &body)
		request.Header.Set("Content-Type", form.FormDataContentType())
		request.Header.Set("X-IBKR-Import", "1")
		if preview {
			request.Header.Set("X-IBKR-Preview", "1")
		}
		response := httptest.NewRecorder()
		app.handleAPI(response, request)
		return response
	}
	upload := func(files ...string) *httptest.ResponseRecorder { return uploadWithPreview(false, files...) }
	expect := func(status int, response *httptest.ResponseRecorder) {
		t.Helper()
		if response.Code != status {
			t.Fatalf("status = %d, want %d: %s", response.Code, status, response.Body.String())
		}
	}

	preview := uploadWithPreview(true, report(open+close))
	expect(http.StatusOK, preview)
	var previewResult ingestion.ImportResult
	if err := json.Unmarshal(preview.Body.Bytes(), &previewResult); err != nil ||
		previewResult.Imported != 1 || len(previewResult.WrittenClosings) != 0 {
		t.Fatalf("unexpected import preview: %s", preview.Body.String())
	}
	for _, table := range []string{"trades", "ibkr_closings", "ibkr_import_history", "ibkr_import_activity", "ibkr_sync_attempts"} {
		var count int
		if err := db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&count); err != nil || count != 0 {
			t.Fatalf("preview left records in %s: %d, %v", table, count, err)
		}
	}

	response := upload(report(close))
	expect(http.StatusOK, response)
	var pending ingestion.ImportResult
	if err := json.Unmarshal(response.Body.Bytes(), &pending); err != nil || len(pending.Pending) != 1 || pending.Imported != 0 {
		t.Fatalf("unexpected pending import: %s", response.Body.String())
	}
	runHistory := serveAPI(t, app, http.MethodGet, "/api/ibkr/runs", "")
	if !strings.Contains(runHistory.Body.String(), `"kind":"xml"`) ||
		!strings.Contains(runHistory.Body.String(), `"status":"completed"`) {
		t.Fatalf("confirmed upload is missing from run history: %s", runHistory.Body.String())
	}
	withRealized := strings.Replace(close, "/>", ` fifoPnlRealized="0"/>`, 1)
	expect(http.StatusOK, upload(report(withRealized)))
	fallback := serveAPI(t, app, http.MethodGet, "/api/trades", "")
	if !strings.Contains(fallback.Body.String(), `"ibkrRealized":0`) || strings.Contains(fallback.Body.String(), `"entry"`) {
		t.Fatalf("unexpected broker P/L record: %s", fallback.Body.String())
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt == 1 {
			// Simulate a record imported before opening dates were stored.
			if _, err := db.Exec("UPDATE trades SET open_date = '', ibkr_close_id = '', opened_at = ''"); err != nil {
				t.Fatal(err)
			}
		}
		response := upload(report(close), report(open), report(open+close))
		expect(http.StatusOK, response)
		var result ingestion.ImportResult
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Imported != 1-attempt || result.Duplicates != attempt || result.OpenContracts != 1 || result.Upgraded != 1-attempt {
			t.Fatalf("attempt %d: unexpected result %+v", attempt, result)
		}
	}
	expect(http.StatusConflict, upload(report(earlier+open+close)))
	expect(http.StatusOK, upload(report(withRealized)))
	listed := serveAPI(t, app, http.MethodGet, "/api/trades", "")
	var trades []trade
	if err := json.Unmarshal(listed.Body.Bytes(), &trades); err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].Entry != 2 || trades[0].Exit != 3 || trades[0].Quantity != 2 ||
		trades[0].Side != "long" || trades[0].OpenDate != "2024-01-02" || trades[0].IBKRCloseID == "" || trades[0].OpenedAt != "2024-01-02T11:00:00" || math.Abs(trades[0].Fees-3.2) > 1e-9 {
		t.Fatalf("unexpected trades: %+v", trades)
	}

	shortField := strings.ReplaceAll(fields, `conid="4321"`, `conid="4322"`)
	shortOpen := `<Trade` + shortField + ` tradeID="4" dateTime="20240104;110000" buySell="SELL" openCloseIndicator="O" quantity="-2" tradePrice="2" ibCommission="2"/>`
	reverse := `<Trade` + shortField + ` tradeID="5" dateTime="20240105;110000" buySell="BUY" openCloseIndicator="C;O" quantity="5" tradePrice="1" ibCommission="0"/>`
	expire := `<Trade` + shortField + ` tradeID="6" dateTime="20240119;160000" buySell="SELL" openCloseIndicator="C" quantity="-2" tradePrice="0" ibCommission="0" notes="Ep"/>`
	exercise := `<Trade` + shortField + ` tradeID="7" dateTime="20240119;160100" buySell="SELL" openCloseIndicator="C" quantity="-1" tradePrice="0" ibCommission="0" fifoPnlRealized="0" notes="Ex"/>`
	for attempt := 0; attempt < 2; attempt++ {
		response := upload(report(shortOpen + reverse + expire + exercise))
		expect(http.StatusOK, response)
		var result ingestion.ImportResult
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil || result.Imported != 3*(1-attempt) ||
			result.Duplicates != 3*attempt || result.Realized != 1-attempt || result.OpenContracts != 0 || len(result.Pending) != 0 {
			t.Fatalf("unexpected lifecycle import: %s", response.Body)
		}
	}
	lifecycle, err := app.queries().QueryClosingLots(context.Background(), query.ClosingQuery{Limit: -1, From: "2024-01-05", To: "2024-01-19"})
	if err != nil || len(lifecycle.Trades) != 3 || lifecycle.NetPnL != 2 {
		t.Fatalf("rebate or settlement lost in review: %+v (%v)", lifecycle, err)
	}

}
