package workbench

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"
)

func TestTradeAPICRUD(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	app := &service{db: db}
	payload := testTradePayload(t, trade{
		ID: "trade-1", Asset: "AAPL", Market: "美股期权", OptionType: "call", Side: "long",
		Strike: 200, Entry: 2.5, Exit: 3.2, Quantity: 5, Multiplier: 100, Fees: 1, Note: "计划内入场",
	})
	created := serveAPI(t, app, http.MethodPost, "/api/trades", payload)
	if created.Code != http.StatusCreated {
		t.Fatalf("POST status = %d, want %d: %s", created.Code, http.StatusCreated, created.Body.String())
	}

	listed := serveAPI(t, app, http.MethodGet, "/api/trades", "")
	if listed.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want %d: %s", listed.Code, http.StatusOK, listed.Body.String())
	}
	var trades []trade
	if err := json.Unmarshal(listed.Body.Bytes(), &trades); err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].ID != "trade-1" || trades[0].Note != "计划内入场" ||
		trades[0].OptionType != "call" || trades[0].Strike != 200 ||
		trades[0].Expiration == "" || trades[0].Multiplier != 100 {
		t.Fatalf("unexpected trades: %+v", trades)
	}

	payload = testTradePayload(t, trade{
		ID: "trade-1", Asset: "AAPL", Market: "美股期权", OptionType: "call", Side: "long",
		Strike: 200, Entry: 2.5, Exit: 3.3, Quantity: 5, Multiplier: 100, Fees: 1, Note: "更新后",
	})
	updated := serveAPI(t, app, http.MethodPut, "/api/trades/trade-1", payload)
	if updated.Code != http.StatusOK {
		t.Fatalf("PUT status = %d, want %d: %s", updated.Code, http.StatusOK, updated.Body.String())
	}
	listed = serveAPI(t, app, http.MethodGet, "/api/trades", "")
	if err := json.Unmarshal(listed.Body.Bytes(), &trades); err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].Exit != 3.3 || trades[0].Note != "更新后" || trades[0].Multiplier != 100 {
		t.Fatalf("PUT did not update trade: %+v", trades)
	}

	deleted := serveAPI(t, app, http.MethodDelete, "/api/trades/trade-1", "")
	if deleted.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, want %d: %s", deleted.Code, http.StatusNoContent, deleted.Body.String())
	}
	listed = serveAPI(t, app, http.MethodGet, "/api/trades", "")
	if err := json.Unmarshal(listed.Body.Bytes(), &trades); err != nil {
		t.Fatal(err)
	}
	if len(trades) != 0 {
		t.Fatalf("expected empty trade list after delete, got %+v", trades)
	}
}

func TestCreateTradeRejectsInvalidInput(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	app := &service{db: db}
	payload := testTradePayload(t, trade{
		ID: "trade-1", Asset: "AAPL", Market: "美股期权", OptionType: "call", Side: "long",
		Strike: 200, Entry: 2.5, Exit: 3.2, Quantity: 0, Multiplier: 100, Fees: 1,
	})
	response := serveAPI(t, app, http.MethodPost, "/api/trades", payload)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("POST status = %d, want %d: %s", response.Code, http.StatusBadRequest, response.Body.String())
	}
}

func TestCreateTradeRejectsMissingOptionDetails(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	app := &service{db: db}
	payload := testTradePayload(t, trade{
		ID: "trade-1", Asset: "AAPL", Market: "美股期权", Side: "long",
		Entry: 2.5, Exit: 3.2, Quantity: 1, Multiplier: 100,
	})
	response := serveAPI(t, app, http.MethodPost, "/api/trades", payload)
	if response.Code != http.StatusBadRequest {
		t.Fatalf("POST status = %d, want %d: %s", response.Code, http.StatusBadRequest, response.Body.String())
	}
}

func TestOpenDatabaseMigratesExistingTradeTable(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trades.db")
	legacyDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = legacyDB.Exec(`
		CREATE TABLE trades (
			id TEXT PRIMARY KEY NOT NULL,
			asset TEXT NOT NULL,
			market TEXT NOT NULL,
			side TEXT NOT NULL,
			trade_date TEXT NOT NULL,
			entry REAL NOT NULL,
			exit REAL NOT NULL,
			quantity REAL NOT NULL,
			fees REAL NOT NULL,
			note TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
		INSERT INTO trades (id, asset, market, side, trade_date, entry, exit, quantity, fees, note)
		VALUES ('legacy-1', 'AAPL', '美股', 'long', '2026-11-28', 10, 12, 1, 0, 'legacy');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := legacyDB.Close(); err != nil {
		t.Fatal(err)
	}

	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	response := serveAPI(t, app, http.MethodGet, "/api/trades", "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET status = %d, want %d: %s", response.Code, http.StatusOK, response.Body.String())
	}
	var trades []trade
	if err := json.Unmarshal(response.Body.Bytes(), &trades); err != nil {
		t.Fatal(err)
	}
	if len(trades) != 1 || trades[0].ID != "legacy-1" || trades[0].OptionType != "" {
		t.Fatalf("legacy trade was not preserved during migration: %+v", trades)
	}
}

func testTradePayload(t *testing.T, item trade) string {
	t.Helper()
	now := time.Now()
	item.Date = now.Format("2006-01-02")
	item.Expiration = now.AddDate(0, 1, 0).Format("2006-01-02")
	payload, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	return string(payload)
}

func serveAPI(t *testing.T, app *service, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	response := httptest.NewRecorder()
	app.handleAPI(response, request)
	return response
}
