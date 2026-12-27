package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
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
	db, err := disposableMySQL(t).Workspace("review")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkReviewWrites(t, db, "SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='forced review failure'")
}

func checkReviewWrites(t *testing.T, db *sql.DB, failure string) {
	t.Helper()
	app := &service{db: db}
	insert := func(id, closing string) {
		t.Helper()
		_, err := ledger.Insert(context.Background(), db, trade{ID: id, IBKRCloseID: closing, Date: "2025-01-02", Asset: "SPY", Expiration: "2025-02-21", Strike: 500, OptionType: "call", Side: "long", Entry: 1, Exit: 2, Multiplier: 100, Quantity: 1})
		if err != nil {
			t.Fatal(err)
		}
	}
	request := func(method, id, body string, status int) string {
		t.Helper()
		w := serveAPI(t, app, method, "/api/trades/"+id, body)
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
	insert("shared", "")
	insert("lot1", "shared")
	insert("lot2", "shared")
	const tags = `[{"kind":"repeat","name":"执行计划"}]`
	request("PATCH", "shared", `{"rating":"C"}`, 204)
	request("PATCH", "lot1", `{"rating":"A","tags":`+tags+`}`, 200)
	check("lot2", "A", tags)
	check("shared", "C", "[]")
	request("DELETE", "lot1", "", 204)
	check("lot2", "A", tags)

	// Fail the second review write after the first has already removed tags.
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TRIGGER fail_rating BEFORE DELETE ON trade_ratings FOR EACH ROW BEGIN " + failure + "; END")
	request("PATCH", "lot2", `{"rating":"","tags":[]}`, 500)
	check("lot2", "A", tags)
	request("DELETE", "lot2", "", 500)
	check("lot2", "A", tags)
	exec("DROP TRIGGER fail_rating")
	request("DELETE", "lot2", "", 204)
	request("DELETE", "lot2", "", 404)
	insert("lot3", "shared")
	check("lot3", "", "[]")
	check("shared", "C", "[]")
}
