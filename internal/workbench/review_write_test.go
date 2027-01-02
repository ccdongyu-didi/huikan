package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/ledger"
)

func TestReviewWrites(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "review.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkReviewWrites(t, db, "SELECT RAISE(ABORT,'forced review failure')")
}

func TestMySQLReviewWrites(t *testing.T) {
	store := disposableMySQL(t)
	db, err := store.Workspace("review")
	if err != nil {
		t.Fatal(err)
	}
	// Reopening a pre-journal workspace must add the missing table while
	// preserving existing ledger records and their source notes.
	_, err = ledger.Insert(context.Background(), db, trade{ID: "before", IBKRCloseID: "older", Note: "原备注",
		Date: "2025-01-02", Asset: "SPY", Expiration: "2025-02-21", Strike: 500, OptionType: "call",
		Side: "long", Entry: 1, Exit: 2, Multiplier: 100, Quantity: 1})
	if err == nil {
		_, err = db.Exec("DROP TABLE closing_notes")
	}
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	db, err = store.Workspace("review")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var note string
	if err = db.QueryRow("SELECT note FROM trades WHERE id='before'").Scan(&note); err != nil || note != "原备注" {
		t.Fatal("lost source note", note, err)
	}
	checkReviewWrites(t, db, "SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='forced review failure'")
}

func checkReviewWrites(t *testing.T, db *sql.DB, failure string) {
	t.Helper()
	if err := initializeReview(db); err != nil {
		t.Fatal(err)
	}
	app := &service{db: db}
	insert := func(id, closing string) {
		t.Helper()
		_, err := ledger.Insert(context.Background(), db, trade{ID: id, IBKRCloseID: closing, Note: "批次-" + id, Date: "2025-01-02", Asset: "SPY", Expiration: "2025-02-21", Strike: 500, OptionType: "call", Side: "long", Entry: 1, Exit: 2, Multiplier: 100, Quantity: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	request := func(method, id, body string, status int) string {
		t.Helper()
		w := serveTradeClient(t, app, method, "/api/trades/"+id, body)
		if w.Code != status {
			t.Fatalf("%s %s: got %d want %d: %s", method, id, w.Code, status, w.Body)
		}
		return w.Body.String()
	}
	check := func(id, rating, tags string) {
		t.Helper()
		var rows []ratedTrade
		w := serveAPI(t, app, "GET", "/api/trades", "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &rows) != nil {
			t.Fatal(w.Body)
		}
		for _, row := range rows {
			if row.ID == id {
				if row.Rating != rating || string(row.Tags) != tags {
					t.Fatalf("%s: %q %s", id, row.Rating, row.Tags)
				}
				return
			}
		}
		t.Fatal("missing trade", id)
	}
	note := func(id, raw string, want ...string) {
		t.Helper()
		var rows []ratedTrade
		w := serveAPI(t, app, "GET", "/api/trades", "")
		if err := json.Unmarshal(w.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.ID != id {
				continue
			}
			if row.Note != raw || (row.ReviewNote == nil) != (len(want) == 0) ||
				(len(want) != 0 && *row.ReviewNote != want[0]) {
				t.Fatalf("unexpected review for %s: %s", id, w.Body)
			}
			return
		}
		t.Fatal("missing trade", id)
	}
	insert("shared", "")
	insert("lot1", "shared")
	insert("lot2", "shared")
	const tags = `[{"kind":"repeat","name":"执行计划"}]`
	request("PATCH", "shared", `{"rating":"C"}`, 204)
	request("PATCH", "lot1", `{"rating":"A","tags":`+tags+`}`, 200)
	check("lot2", "A", tags)
	check("shared", "C", "[]")
	request("PATCH", "missing", `{"note":"无记录"}`, 409)
	request("PATCH", "shared", `{"note":"  手工  "}`, 204)
	request("PATCH", "lot1", `{"note":"计划内减仓"}`, 204)
	request("PATCH", "lot1", `{"note":"`+strings.Repeat("字", 301)+`","rating":"B"}`, 400)
	note("lot1", "批次-lot1", "计划内减仓")
	note("lot2", "批次-lot2", "计划内减仓")
	note("shared", "手工")
	request("PATCH", "lot2", `{"note":""}`, 204)
	note("lot1", "批次-lot1", "")
	request("PATCH", "lot2", `{"note":"`+strings.Repeat("字", 300)+`"}`, 204)
	request("DELETE", "lot1", "", 204)
	check("lot2", "A", tags)

	// A failed rating change or delete must roll back the note and tags as well.
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER fail_rating BEFORE DELETE ON trade_ratings FOR EACH ROW BEGIN " + failure + "; END")
	request("PATCH", "lot2", `{"note":"未提交","rating":"","tags":[]}`, 500)
	check("lot2", "A", tags)
	request("DELETE", "lot2", "", 500)
	check("lot2", "A", tags)
	note("lot2", "批次-lot2", strings.Repeat("字", 300))
	exec("DROP TRIGGER fail_rating")
	request("DELETE", "lot2", "", 204)
	request("DELETE", "lot2", "", 409)
	insert("lot3", "shared")
	check("lot3", "", "[]")
	note("lot3", "批次-lot3")
	note("shared", "手工")
	check("shared", "C", "[]")
	checkReviewRowLifecycle(t, db, failure)
}
