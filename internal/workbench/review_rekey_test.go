package workbench

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"huikan/internal/ledger"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

// A synthetic broker correction supplies the proof explicitly. A matching row
// ID alone has no such authority, including the importer duplicate branch.
func applyReviewCorrection(s *service, rows ...ledger.RowChange) error {
	ctx := context.Background()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	b, err := s.trading().BeginImport(ctx, tx)
	if err != nil {
		return err
	}
	var matches []ledger.Match
	for _, r := range rows {
		matches = append(matches, ledger.Match{Trade: ledger.Trade{ID: r.ID}, CloseID: strings.TrimPrefix(r.To, "close:")})
	}
	if err = b.Before(matches); err != nil {
		return err
	}
	for _, r := range rows {
		if _, err = tx.Exec("UPDATE trades SET ibkr_close_id=? WHERE id=?", strings.TrimPrefix(r.To, "close:"), r.ID); err != nil {
			return err
		}
		b.Rows = append(b.Rows, r)
	}
	if err = b.Finish(); err != nil {
		return err
	}
	return tx.Commit()
}
func reviewMarks(t *testing.T, db *sql.DB, key string) review.Marks {
	t.Helper()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	m, err := review.ReadMarks(context.Background(), tx, key)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestReviewRekeyDecisions(t *testing.T) {
	for _, mode := range []string{"transfer", "old survives", "explicit empty", "occupied", "many to one", "failed transfer"} {
		t.Run(mode, func(t *testing.T) {
			s := reviewFixture(t)
			putReviewLot(t, s, "x", "old", "A", reviewDay)
			putReviewLot(t, s, "y", "other", "A", reviewDay)
			if mode == "old survives" {
				putReviewLot(t, s, "z", "old", "", reviewDay)
			}
			if mode == "occupied" || mode == "explicit empty" {
				putReviewLot(t, s, "target", "new", "A", reviewDay)
			} else {
				reviewExec(t, s, "INSERT INTO ibkr_close_accounts(close_id,account) VALUES('new','A')")
			}
			d := getReviewDay(t, s, reviewDay)
			cmd := adjustment(d, []string{"close:old", "close:other"})
			if mode == "occupied" {
				cmd.Keep = []string{"close:new"}
			}
			groupCall(t, s, "PUT", cmd, 200)
			reviewExec(t, s, "INSERT INTO trade_ratings(is_closing,ref_id,rating) VALUES(1,'old','A')")
			reviewExec(t, s, "INSERT INTO closing_notes VALUES('old','')")
			if mode == "explicit empty" {
				reviewExec(t, s, "INSERT INTO closing_notes VALUES('new','')")
			}
			if mode == "many to one" {
				reviewExec(t, s, "INSERT INTO closing_notes VALUES('other','另一个来源')")
			}
			d = getReviewDay(t, s, reviewDay)
			changeGroupNote(t, s, d, d.Groups[0].Group, "原组", 200)
			rows := []ledger.RowChange{{ID: "x", From: "close:old", To: "close:new", Proven: true}}
			if mode == "many to one" {
				rows = append(rows, ledger.RowChange{ID: "y", From: "close:other", To: "close:new", Proven: true})
			}
			if mode == "failed transfer" {
				reviewExec(t, s, "CREATE TRIGGER fail_move BEFORE DELETE ON trade_ratings BEGIN SELECT RAISE(ABORT,'test'); END")
			}
			err := applyReviewCorrection(s, rows...)
			old, now := reviewMarks(t, s.db, "close:old"), reviewMarks(t, s.db, "close:new")
			next := getReviewDay(t, s, reviewDay)
			if mode == "failed transfer" {
				if err == nil || old.Rating != "A" || !now.Empty() || next.Version != d.Version {
					t.Fatal(err, old, now, next)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "old survives" {
				if !now.Empty() || old.Rating != "A" || len(next.Groups) != 1 || len(next.Pending) != 0 {
					t.Fatal(old, now, next)
				}
				return
			}
			if !old.Empty() {
				t.Fatal("original still active", old)
			}
			switch mode {
			case "many to one":
				if len(next.Pending) != 2 || len(next.Singles) != 0 || len(next.Groups) != 1 || !next.Groups[0].Automatic || len(next.History) != 1 || !now.Empty() {
					t.Fatal(now, next)
				}
				dismiss := adjustment(next)
				dismiss.Keep = next.Groups[0].Members
				dismiss.Source = []tradeapp.Expected{expected(next.Groups[0].Group)}
				groupCall(t, s, "PUT", dismiss, 400)
				for _, p := range next.Pending {
					if p.Previous == nil || p.Ref != "close:new" {
						t.Fatal(p)
					}
					dismiss.Resolve = append(dismiss.Resolve, p.ID)
				}
				groupCall(t, s, "PUT", dismiss, 200)
				resolved := getReviewDay(t, s, reviewDay)
				if len(resolved.Pending) != 2 || resolved.Pending[0].Open() || resolved.Pending[1].Open() || resolved.Pending[0].Previous == nil || !resolved.Items[0].Kept {
					t.Fatal(resolved)
				}
			case "explicit empty":
				if now.Note == nil || *now.Note != "" || now.Rating != "" || len(next.Pending) != 1 || next.Pending[0].Previous.Rating != "A" || len(next.Groups) != 1 {
					t.Fatal(now, next)
				}
			case "occupied":
				if len(next.Groups) != 1 || !next.Groups[0].Automatic || !next.Groups[0].Kept || len(next.History) != 1 || len(next.Pending) != 1 || len(next.Singles) != 1 || !next.Items[0].Kept || !next.Items[1].Kept {
					t.Fatal(now, next)
				}
			default:
				if now.Note == nil || *now.Note != "" || now.Rating != "A" || len(next.Groups) != 1 || next.Groups[0].Note != "原组" || len(next.Pending) != 0 {
					t.Fatal(now, next)
				}
			}
		})
	}
}

func checkReviewRowLifecycle(t *testing.T, db *sql.DB, fail string) {
	t.Helper()
	s := &service{db: db}
	d := seedManualDay(t, s, "review-x", "review-y", "review-z")
	groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
	d = getReviewDay(t, s, reviewDay)
	original := d.Items[0].Rows[0]
	changed := reviewTrade(original.ID)
	changed.Date = "2026-03-03"
	tradeWrite(t, s, "PUT", original.ID, reviewJSON(t, changed), 200, original.Token)
	later := getReviewDay(t, s, reviewDay)
	if later.Version == d.Version || len(later.Groups) != 1 || len(later.Groups[0].Members) != 2 || len(later.Pending) != 1 {
		t.Fatal(later)
	}
	earlier := getReviewDay(t, s, changed.Date)
	if len(earlier.Singles) != 1 || earlier.Items[0].Kept {
		t.Fatal(earlier)
	}
	first := later.Items[0].Rows[0]
	reviewExec(t, s, "CREATE TRIGGER fail_membership BEFORE DELETE ON review_group_members FOR EACH ROW BEGIN "+fail+"; END")
	tradeWrite(t, s, "DELETE", first.ID, "", 500, first.Token)
	reviewExec(t, s, "DROP TRIGGER fail_membership")
	if now := getReviewDay(t, s, reviewDay); now.Version != later.Version {
		t.Fatal("partial cleanup")
	}
	tradeWrite(t, s, "DELETE", first.ID, "", 204, first.Token)
	if createReviewTrade(t, s, reviewTrade(first.ID)) == first.Token {
		t.Fatal("old write authorized")
	}
	now := getReviewDay(t, s, reviewDay)
	if len(now.Groups) != 0 || len(now.History) != 1 || len(now.Singles) != 2 || now.Items[0].Kept {
		t.Fatal(now)
	}
}

func TestReviewRekeyGroupedAndCandidateDeleted(t *testing.T) {
	s := reviewFixture(t)
	f := reviewFill(t, "converted", "20260304", "20260304;110000", "SELL", "C", "1")
	f.Source.Realized = "0"
	id := "ibkr-realized-" + ledger.CloseKey("A", f.ID)
	d := seedManualDay(t, s, id, "remaining")
	old := d.Items[0].Rows[0]
	tradeWrite(t, s, "PATCH", id, `{"rating":"B","note":"不应转移"}`, 204, old.Token)
	groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
	d = getReviewDay(t, s, reviewDay)
	changeGroupNote(t, s, d, d.Groups[0].Group, "保留原组", 200)
	reviewExec(t, s, "CREATE TRIGGER reject_rekey BEFORE INSERT ON review_group_pending BEGIN SELECT RAISE(ABORT,'test'); END")
	importReviewFills(t, s, 500, false, f)
	checkRowCount(t, s.db, "ibkr_import_history", 0)
	checkRowCount(t, s.db, "trade_ratings", 1)
	if after := getReviewDay(t, s, reviewDay); after.Version != d.Version || len(after.Groups) != 1 {
		t.Fatal(after)
	}
	reviewExec(t, s, "DROP TRIGGER reject_rekey")
	importReviewFills(t, s, 200, false, f)
	newDay := getReviewDay(t, s, reviewDay)
	if len(newDay.History) != 1 || newDay.History[0].Note != "保留原组" || len(newDay.Pending) != 1 || newDay.Pending[0].Previous.Rating != "B" || len(newDay.Singles) != 2 || len(newDay.Suggestions) != 0 {
		t.Fatal(newDay)
	}
	item := newDay.Items[0]
	if item.Ref != newDay.Pending[0].Ref || item.Rows[0].Token == old.Token {
		t.Fatal(item)
	}
	tradeWrite(t, s, "DELETE", id, "", 204, item.Rows[0].Token)
	createReviewTrade(t, s, reviewTrade(id))
	final := getReviewDay(t, s, reviewDay)
	if len(final.Pending) != 1 || final.Pending[0].Ref != "" || final.Pending[0].Previous.Rating != "B" || len(final.Singles) != 2 {
		t.Fatal(final)
	}
	if rows := serveAPI(t, s, "GET", "/api/trades", ""); strings.Contains(rows.Body.String(), "不应转移") {
		t.Fatal(rows.Body)
	}
}

func TestReviewMaskedBatchEdit(t *testing.T) {
	s := reviewFixture(t)
	x := reviewTrade("prior-manual")
	x.Note = "原手工记录"
	createReviewTrade(t, s, x)
	reviewExec(t, s, "INSERT INTO ibkr_close_accounts(close_id,account) VALUES('broker','A')")
	if err := applyReviewCorrection(s, ledger.RowChange{ID: x.ID, From: "trade:" + x.ID, To: "close:broker"}); err != nil {
		t.Fatal(err)
	}
	d := getReviewDay(t, s, reviewDay)
	if len(d.Pending) != 1 || d.Items[0].Rows[0].Note != "" {
		t.Fatal(d)
	}
	cmd := adjustment(d)
	cmd.Resolve = []string{d.Pending[0].ID}
	groupCall(t, s, "PUT", cmd, 200)
	x.Note = ""
	x.Strike = 505
	tradeWrite(t, s, "PUT", x.ID, reviewJSON(t, x), 200, d.Items[0].Rows[0].Token)
	checkRowCount(t, s.db, "trades WHERE note='原手工记录'", 1)
	if rows := serveAPI(t, s, "GET", "/api/trades", ""); strings.Contains(rows.Body.String(), "原手工记录") {
		t.Fatal(rows.Body)
	}
	x.Note = "新批次备注"
	tradeWrite(t, s, "PUT", x.ID, reviewJSON(t, x), 200, d.Items[0].Rows[0].Token)
	after := getReviewDay(t, s, reviewDay)
	if *after.Pending[0].Previous.Note != "原手工记录" || after.Items[0].Rows[0].Note != x.Note {
		t.Fatal(after)
	}
}
