package workbench

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/query"
)

func reviewFixture(t *testing.T) *service {
	t.Helper()
	db, err := openDatabase(filepath.Join(t.TempDir(), "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return &service{db: db}
}
func reviewJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
func reviewTrade(id string) trade {
	return trade{ID: id, Asset: "SPY", Side: "long", OptionType: "call", Strike: 500, Multiplier: 100, Quantity: 1, Entry: 1, Exit: 2, Date: "2026-03-04", Expiration: "2026-04-17"}
}
func createReviewTrade(t *testing.T, s *service, x trade) string {
	t.Helper()
	w := serveAPI(t, s, "POST", "/api/trades", reviewJSON(t, x))
	var row query.PageTrade
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &row) != nil || row.TradeTarget == "" {
		t.Fatal(w.Code, w.Body)
	}
	return row.TradeTarget
}
func tradeWrite(t *testing.T, s *service, method, id, body string, want int, headers ...string) {
	t.Helper()
	req := httptest.NewRequest(method, "/api/trades/"+id, strings.NewReader(body))
	for _, target := range headers {
		if target == "*" {
			req.Header.Add("If-None-Match", "*")
		} else {
			req.Header.Add("X-Trade-Target", target)
		}
	}
	w := httptest.NewRecorder()
	s.handleAPI(w, req)
	if w.Code != want || w.Header().Get("X-Workspace-Changed") != "" {
		t.Fatalf("%s: got %d want %d: %s", method, w.Code, want, w.Body)
	}
}
func importReviewFills(t *testing.T, s *service, status int, preview bool, fills ...ingestion.Fill) ingestion.ImportResult {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/import/ibkr", nil)
	if preview {
		req.Header.Set("X-IBKR-Preview", "1")
	}
	w := httptest.NewRecorder()
	s.ingest().FinishIBKRImport(w, req, fills, nil, ingestion.ImportResult{}, nil)
	if w.Code != status {
		t.Fatalf("import %d wanted %d: %s", w.Code, status, w.Body)
	}
	var result ingestion.ImportResult
	if status == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &result) != nil {
		t.Fatal(w.Body)
	}
	return result
}

func TestReviewTarget(t *testing.T) {
	s := reviewFixture(t)
	x := reviewTrade("same")
	token := createReviewTrade(t, s, x)
	b := reviewJSON(t, x)
	tradeWrite(t, s, "PUT", x.ID, b, 400, token, token)
	tradeWrite(t, s, "PUT", x.ID, b, 400, token, "*")
	tradeWrite(t, s, "PUT", x.ID, b, 412, "*")
	tradeWrite(t, s, "PUT", "fresh", b, 200, "*")
	tradeWrite(t, s, "PUT", "fresh", b, 412, "*")
	tradeWrite(t, s, "PATCH", x.ID, `{"rating":"A"}`, 409)
	tradeWrite(t, s, "PATCH", x.ID, `{"rating":"A"}`, 204, token)
	tradeWrite(t, s, "PATCH", x.ID, `{"note":"saved"}`, 204, token)
	other := reviewFixture(t)
	if token == createReviewTrade(t, other, x) {
		t.Fatal("workspace key reused")
	}
	tradeWrite(t, other, "DELETE", x.ID, "", 409, token)
	tradeWrite(t, s, "DELETE", x.ID, "", 204, token)
	tradeWrite(t, s, "PUT", x.ID, b, 409, token)
	checkRowCount(t, s.db, "trades WHERE id='same'", 0)
	if _, err := s.db.Exec("INSERT INTO trade_ratings VALUES(0,'same','B')"); err != nil {
		t.Fatal(err)
	}
	next := createReviewTrade(t, s, x)
	if token == next {
		t.Fatal("reused token")
	}
	tradeWrite(t, s, "PATCH", x.ID, `{"rating":"C"}`, 409, token)
	tradeWrite(t, s, "DELETE", x.ID, "", 409, token)
	checkRowCount(t, s.db, "trade_ratings", 0)
	checkRowCount(t, s.db, "review_group_pending WHERE kind='orphan'", 1)
}

func TestReviewRekey(t *testing.T) { checkReviewRekey(t, reviewFixture(t).db) }
func TestMySQLReviewRekey(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("trades")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkReviewRekey(t, db)
}
func checkReviewRekey(t *testing.T, db *sql.DB) {
	s := &service{db: db}
	close := reviewFill(t, "z", "20260304", "20260304;110000", "SELL", "C", "1")
	close.Source.Realized = "0"
	id := ledger.CloseKey("A", "z")
	x := reviewTrade("ibkr-realized-" + id)
	x.Note = "private-original"
	token := createReviewTrade(t, s, x)
	tradeWrite(t, s, "PATCH", x.ID, `{"rating":"A","tags":[{"kind":"repeat","name":"分批"}]}`, 200, token)
	importReviewFills(t, s, 200, true, close)
	checkRowCount(t, db, "review_group_pending", 0)
	checkRowCount(t, db, "trade_ratings", 1)
	for i := 0; i < 2; i++ {
		result := importReviewFills(t, s, 200, false, close)
		if result.Duplicates != 1 || result.Upgraded != 0 || result.Imported != 0 {
			t.Fatal(result)
		}
		checkRowCount(t, db, "review_group_pending", 1)
		checkRowCount(t, db, "trade_ratings", 0)
		checkRowCount(t, db, "trade_tags", 0)
		rows := serveAPI(t, s, "GET", "/api/trades", "")
		if rows.Code != 200 || strings.Contains(rows.Body.String(), x.Note) || !strings.Contains(rows.Body.String(), "close:"+id) {
			t.Fatal(rows.Body)
		}
	}
	var raw string
	if err := db.QueryRow("SELECT details FROM review_group_pending WHERE kind='remap'").Scan(&raw); err != nil || !strings.Contains(raw, x.Note) || !strings.Contains(raw, "分批") || !strings.Contains(raw, `"rating":"A"`) {
		t.Fatal(raw, err)
	}
	for _, b := range []string{`{"rating":"B"}`, `{"tags":[]}`, `{"note":"late"}`} {
		tradeWrite(t, s, "PATCH", x.ID, b, 409, token)
	}
	tradeWrite(t, s, "PUT", x.ID, reviewJSON(t, x), 409, token)
	tradeWrite(t, s, "DELETE", x.ID, "", 409, token)
	open := reviewFill(t, "open", "20260304", "20260304;100000", "BUY", "O", "1")
	importReviewFills(t, s, 200, false, open, close)
	if rows := serveAPI(t, s, "GET", "/api/trades", ""); strings.Contains(rows.Body.String(), x.Note) {
		t.Fatal("note leaked after upgrade")
	}
	checkRowCount(t, db, "review_group_pending", 1)
}
