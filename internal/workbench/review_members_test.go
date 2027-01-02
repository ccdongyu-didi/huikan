package workbench

import (
	"context"
	"encoding/json"
	"huikan/internal/ledger"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
	"slices"
	"strings"
	"testing"
)

func reviewExec(t *testing.T, s *service, stmt string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(stmt, args...); err != nil {
		t.Fatal(err)
	}
}

func seedManualDay(t *testing.T, s *service, ids ...string) tradeapp.Day {
	t.Helper()
	for _, id := range ids {
		createReviewTrade(t, s, reviewTrade(id))
	}
	return getReviewDay(t, s, reviewDay)
}

func TestReviewGroupAdjustment(t *testing.T) {
	s := reviewFixture(t)
	d := seedManualDay(t, s, "a", "b", "c", "d", "e", "f")
	refs := d.Singles
	groupCall(t, s, "PUT", adjustment(d, refs[:3], refs[3:5]), 200)
	d = getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 2 || len(d.Singles) != 1 {
		t.Fatal(d)
	}
	a, b := d.Groups[0].Group, d.Groups[1].Group
	if len(a.Members) != 3 {
		a, b = b, a
	}
	changeGroupNote(t, s, d, a, "甲", 200)
	changeGroupNote(t, s, d, b, "乙", 200)
	d = getReviewDay(t, s, reviewDay)
	a.Version++
	b.Version++
	shift := adjustment(d, refs[:2], refs[2:])
	shift.Groups[0].ID = a.ID
	shift.Groups[1].ID = b.ID
	shift.Source = []tradeapp.Expected{expected(a)}
	groupCall(t, s, "PUT", shift, 400)
	shift.Groups[1].ID = ""
	groupCall(t, s, "PUT", shift, 409)
	shift.Groups[1].ID = b.ID
	shift.Source = append(shift.Source, expected(b))
	shift.Source[1].Version--
	groupCall(t, s, "PUT", shift, 409)
	shift.Source[1].Version++
	shift.Groups[1].Members = refs[3:]
	groupCall(t, s, "PUT", shift, 400)
	shift.Groups[1].Members = refs[1:]
	groupCall(t, s, "PUT", shift, 400)
	shift.Groups[1].Members = refs[2:]
	shift.Groups[0].ID = "missing"
	groupCall(t, s, "PUT", shift, 400)
	shift.Groups[0].ID = a.ID
	reviewExec(t, s, "CREATE TRIGGER reject_move BEFORE INSERT ON review_group_members WHEN NEW.ref_id='e' BEGIN SELECT RAISE(ABORT,'test'); END")
	groupCall(t, s, "PUT", shift, 500)
	reviewExec(t, s, "DROP TRIGGER reject_move")
	if current := getReviewDay(t, s, reviewDay); reviewJSON(t, d) != reviewJSON(t, current) {
		t.Fatal("partial adjustment")
	}
	var saved tradeapp.Receipt
	if err := json.Unmarshal(groupCall(t, s, "PUT", shift, 200), &saved); err != nil {
		t.Fatal(err)
	}
	d = getReviewDay(t, s, reviewDay)
	if d.Version != saved.Version || len(saved.Groups) != 2 || len(d.Singles) > 0 {
		t.Fatal(saved, d)
	}
	for _, g := range d.Groups {
		if g.ID == a.ID && (g.Note != "甲" || len(g.Members) != 2) || g.ID == b.ID && (g.Note != "乙" || len(g.Members) != 4) {
			t.Fatal(g)
		}
	}
	merge := adjustment(d, refs)
	merge.Source = shift.Source
	merge.Groups[0].ID = a.ID
	groupCall(t, s, "PUT", merge, 200)
	d = getReviewDay(t, s, reviewDay)
	if len(d.History) != 1 || d.History[0].Note != "乙" || d.History[0].ClosedAt == "" || len(d.Groups) != 1 || d.Groups[0].Note != "甲" {
		t.Fatal(d)
	}
	changeGroupNote(t, s, d, d.History[0], "无效", 409)
	split := adjustment(d, refs[:3], refs[3:])
	split.Source = []tradeapp.Expected{expected(a)}
	split.Groups[0].ID = a.ID
	groupCall(t, s, "PUT", split, 200)
	d = getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 2 {
		t.Fatal(d)
	}
	for _, g := range d.Groups {
		if len(g.Members) != 3 || g.ID != a.ID && (g.Note != "" || g.Version != 1) {
			t.Fatal(g)
		}
	}
}

func TestReviewPatchAndProjection(t *testing.T) {
	s := reviewFixture(t)
	seedManualDay(t, s, "a", "b")
	reviewExec(t, s, "UPDATE trades SET strike=0 WHERE id='b'")
	d := getReviewDay(t, s, reviewDay)
	groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
	d = getReviewDay(t, s, reviewDay)
	g := d.Groups[0]
	if g.Net != nil || g.Known == nil || *g.Known != 100 || g.Missing != 1 || len(d.Items) != 2 || len(g.Members) != 2 {
		t.Fatal(g)
	}
	payload := func(k string, v any) map[string]any {
		return map[string]any{"date": reviewDay, "membershipVersion": d.Version, "id": g.ID, "reviewVersion": g.Version, k: v}
	}
	for k, v := range map[string]any{"name": strings.Repeat("甲", 61), "note": strings.Repeat("文", 301), "rating": "D", "tags": []review.Tag{{Kind: "unknown", Name: "标签"}}, "netPnLUSD": 8} {
		groupCall(t, s, "PATCH", payload(k, v), 400)
	}
	p := payload("name", strings.Repeat("甲", 60))
	p["note"] = strings.Repeat("文", 300)
	p["rating"] = "A"
	p["tags"] = []review.Tag{{Kind: "repeat", Name: "ABC"}, {Kind: "repeat", Name: "abc"}}
	groupCall(t, s, "PATCH", p, 200)
	g.Version++
	groupCall(t, s, "PATCH", payload("tags", []review.Tag{}), 200)
	g.Version++
	current := getReviewDay(t, s, reviewDay)
	if gg := current.Groups[0]; len(gg.Tags) != 0 || gg.Rating != "A" || gg.Name != p["name"] || gg.Note != p["note"] || gg.Version != g.Version || current.Version != d.Version {
		t.Fatal(gg)
	}
	clear := payload("rating", "")
	clear["name"] = ""
	clear["note"] = ""
	groupCall(t, s, "PATCH", clear, 200)
	if gg := getReviewDay(t, s, reviewDay).Groups[0]; gg.Name != "" || gg.Note != "" || gg.Rating != "" {
		t.Fatal(gg)
	}
	for _, bad := range []string{"", "date=2026-02-29", "date=" + reviewDay + "&date=" + reviewDay, "date=" + reviewDay + "&user=a"} {
		groupCall(t, s, "GET", bad, 400)
	}
}

func putReviewLot(t *testing.T, s *service, id, closing, account, date string) {
	t.Helper()
	x := reviewTrade(id)
	x.IBKRCloseID = closing
	x.Date = date
	if _, err := ledger.Insert(context.Background(), s.db, x); err != nil {
		t.Fatal(err)
	}
	if account != "" {
		reviewExec(t, s, "INSERT INTO ibkr_close_accounts(close_id,account) VALUES(?,?)", closing, account)
	}
}

func TestReviewScopeAndDelete(t *testing.T) {
	s := reviewFixture(t)
	createReviewTrade(t, s, reviewTrade("one"))
	putReviewLot(t, s, "a", "one", "A", reviewDay)
	putReviewLot(t, s, "b", "one", "", reviewDay)
	putReviewLot(t, s, "c", "two", "A", reviewDay)
	putReviewLot(t, s, "d", "three", "B", reviewDay)
	putReviewLot(t, s, "e", "four", "", reviewDay)
	putReviewLot(t, s, "f", "bad", "A", reviewDay)
	putReviewLot(t, s, "g", "bad", "", "2026-03-03")
	putReviewLot(t, s, "h", "yesterday", "A", "2026-03-03")
	reviewExec(t, s, "UPDATE trades SET asset='QQQ',strike=400 WHERE id='c'")
	d := getReviewDay(t, s, reviewDay)
	if len(d.Items) != 6 || len(d.Singles) != 6 || len(d.Suggestions) != 0 {
		t.Fatal(d)
	}
	for _, id := range []string{"trade:one", "close:three", "close:four", "close:bad", "close:one"} {
		groupCall(t, s, "PUT", adjustment(d, []string{"close:one", id}), 400)
	}
	for _, id := range []string{"trade:a", "close:yesterday", "close:unknown"} {
		groupCall(t, s, "PUT", adjustment(d, []string{"close:one", id}), 404)
	}
	var scoped tradeapp.Day
	if err := json.Unmarshal(groupCall(t, s, "GET", "date="+reviewDay+"&account=A", 200), &scoped); err != nil {
		t.Fatal(err)
	}
	if len(scoped.Items) != 3 || scoped.Account != "A" || scoped.Version == d.Version {
		t.Fatal(scoped)
	}
	groupCall(t, s, "PUT", adjustment(scoped, []string{"close:one", "close:three"}), 404)
	groupCall(t, s, "PUT", adjustment(scoped, []string{"close:one", "close:two"}), 200)
	d = getReviewDay(t, s, reviewDay)
	changeGroupNote(t, s, d, d.Groups[0].Group, "保留历史", 200)
	if *d.Groups[0].Net != 300 {
		t.Fatal(d)
	}
	token := func(id string) string {
		for _, i := range d.Items {
			for _, l := range i.Rows {
				if l.ID == id {
					return l.Token
				}
			}
		}
		t.Fatal("no target", id)
		return ""
	}
	tradeWrite(t, s, "PATCH", "a", `{"rating":"B","note":"整笔"}`, 204, token("a"))
	tradeWrite(t, s, "DELETE", "a", "", 204, token("a"))
	d = getReviewDay(t, s, reviewDay)
	if *d.Groups[0].Net != 200 || d.Groups[0].Note != "保留历史" {
		t.Fatal(d)
	}
	checkRowCount(t, s.db, "trade_ratings", 1)
	reviewExec(t, s, "CREATE TRIGGER refuse_cleanup BEFORE DELETE ON review_group_members BEGIN SELECT RAISE(ABORT,'test'); END")
	tradeWrite(t, s, "DELETE", "b", "", 500, token("b"))
	checkRowCount(t, s.db, "trade_ratings", 1)
	checkRowCount(t, s.db, "closing_notes", 1)
	if current := getReviewDay(t, s, reviewDay); current.Version != d.Version {
		t.Fatal(current)
	}
	reviewExec(t, s, "DROP TRIGGER refuse_cleanup")
	tradeWrite(t, s, "DELETE", "b", "", 204, token("b"))
	checkRowCount(t, s.db, "trade_ratings", 0)
	checkRowCount(t, s.db, "closing_notes", 0)
	d = getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 0 || len(d.History) != 1 || len(d.Pending) != 1 || d.Pending[0].Open() || !slices.Contains(d.Singles, "trade:one") || !slices.Contains(d.Singles, "close:two") {
		t.Fatal(d)
	}
	tradeWrite(t, s, "DELETE", "c", "", 204, token("c"))
	if got := getReviewDay(t, s, reviewDay); len(got.History) != 1 || got.History[0].Note != "保留历史" {
		t.Fatal(got)
	}
}

func TestReviewUnchangedAdjustment(t *testing.T) {
	s := reviewFixture(t)
	d := seedManualDay(t, s, "a", "b", "c")
	start := adjustment(d, d.Singles[:2])
	start.Keep = d.Singles[2:]
	groupCall(t, s, "PUT", start, 200)
	d = getReviewDay(t, s, reviewDay)
	g := d.Groups[0].Group
	again := adjustment(d, []string{g.Members[1], g.Members[0]})
	again.Groups[0].ID = g.ID
	again.Source = []tradeapp.Expected{expected(g)}
	again.Keep = d.Singles
	reviewExec(t, s, "CREATE TRIGGER no_rewrite BEFORE DELETE ON review_group_members BEGIN SELECT RAISE(ABORT,'unnecessary rewrite'); END")
	var receipt tradeapp.Receipt
	if err := json.Unmarshal(groupCall(t, s, "PUT", again, 200), &receipt); err != nil || receipt.Version != d.Version || !slices.Equal(receipt.Groups, again.Source) {
		t.Fatal(err, receipt)
	}
	if got := getReviewDay(t, s, reviewDay); got.Version != d.Version {
		t.Fatal("unchanged membership invalidated preview")
	}
	changeGroupNote(t, s, d, g, "独立组评", 200)
	groupCall(t, s, "PUT", again, 409)
}
