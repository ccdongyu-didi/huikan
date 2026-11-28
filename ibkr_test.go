package main

import (
	"bytes"
	"encoding/json"
	"math"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestIBKRBatchImport(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}

	report := func(rows string) string {
		return `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123"><Trades>` +
			rows + `</Trades></FlexStatement></FlexStatements></FlexQueryResponse>`
	}
	const fields = ` currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20240119" strike="100" multiplier="100" putCall="C" ibCommissionCurrency="USD"`
	open := `<Trade` + fields + ` tradeID="1" dateTime="20240102;110000" buySell="BUY" openCloseIndicator="O" quantity="3" tradePrice="2" ibCommission="-3"/>`
	close := `<Trade` + fields + ` tradeID="2" dateTime="20240103;110000" buySell="SELL" openCloseIndicator="C" quantity="-2" tradePrice="3" ibCommission="-1" taxes="-0.2"/>`
	earlier := `<Trade` + fields + ` tradeID="3" dateTime="20240101;110000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="1" ibCommission="-1"/>`
	upload := func(files ...string) *httptest.ResponseRecorder {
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
		response := httptest.NewRecorder()
		app.handleAPI(response, request)
		return response
	}
	expect := func(status int, response *httptest.ResponseRecorder) {
		t.Helper()
		if response.Code != status {
			t.Fatalf("status = %d, want %d: %s", response.Code, status, response.Body.String())
		}
	}

	expect(http.StatusBadRequest, upload(report(close)))
	for attempt := 0; attempt < 2; attempt++ {
		response := upload(report(close), report(open), report(open+close))
		expect(http.StatusOK, response)
		var result ibkrImportResult
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if result.Imported != 1-attempt || result.Duplicates != attempt || result.OpenContracts != 1 {
			t.Fatalf("attempt %d: unexpected result %+v", attempt, result)
		}
	}
	expect(http.StatusConflict, upload(report(earlier+open+close)))
	listed := serveAPI(t, app, http.MethodGet, "/api/trades", "")
	var trades []trade
	if err := json.Unmarshal(listed.Body.Bytes(), &trades); err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].Entry != 2 || trades[0].Exit != 3 || trades[0].Quantity != 2 ||
		trades[0].Side != "long" || math.Abs(trades[0].Fees-3.2) > 1e-9 {
		t.Fatalf("unexpected trades: %+v", trades)
	}
}
