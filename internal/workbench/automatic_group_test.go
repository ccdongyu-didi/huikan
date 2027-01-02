package workbench

import (
	"context"
	"os"
	"os/exec"
	"slices"
	"testing"

	"huikan/internal/agent"
	"huikan/internal/ingestion"
	"huikan/internal/positions"
	"huikan/internal/review"
	"huikan/internal/tradeapp"
)

func autoFills(t *testing.T) []ingestion.Fill {
	t.Helper()
	f := []ingestion.Fill{
		reviewFill(t, "o1", "20260302", "20260302;110000", "BUY", "O", "1"),
		reviewFill(t, "o2", "20260303", "20260303;110000", "BUY", "O", "2"),
		reviewFill(t, "x", "20260304", "20260304;100000", "SELL", "C", "2"),
		reviewFill(t, "y", "20260304", "20260304;101000", "SELL", "C", "1"),
	}
	f[0].Source.Price = "1"
	f[3].Source.Price = "0.5"
	return f
}

func TestAutomaticGroup(t *testing.T) { checkAutomaticGroup(t, reviewFixture(t)) }
func TestMySQLAutomaticGroup(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("automatic")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkAutomaticGroup(t, &service{db: db})
}

func checkAutomaticGroup(t *testing.T, s *service) {
	t.Helper()
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	ctx := context.Background()
	f := autoFills(t)
	importReviewFills(t, s, 200, true, f...)
	checkRowCount(t, s.db, "review_groups", 0)
	checkRowCount(t, s.db, "review_group_members", 0)
	importReviewFills(t, s, 200, false, f...)
	read := func() tradeapp.Day { return getReviewDay(t, s, reviewDay) }
	initial := read()
	if len(initial.Groups) != 1 || len(initial.Singles) != 1 || initial.TransactionCount != 2 {
		t.Fatalf("need one group and one exit: %+v", initial)
	}
	a := initial.Groups[0]
	if !a.Automatic || a.Kept || len(a.LotIDs) != 2 || len(a.Members) != 1 || a.Net == nil || *a.Net != 100 {
		t.Fatalf("wrong automatic group: %+v", a.Group)
	}
	checkRowCount(t, s.db, "review_group_members WHERE group_id IS NOT NULL", 1)
	importReviewFills(t, s, 200, false, f...)
	if err := initializeReview(s.db); err != nil {
		t.Fatal(err)
	}
	if d := read(); d.Version != initial.Version || len(d.Groups) != 1 || d.Groups[0].ID != a.ID {
		t.Fatal("unstable after import/restart", d)
	}
	book, err := s.readBook(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	page := book.page(book.Select(tradeapp.Filter{}), true)
	if len(page.Transactions) != 2 || len(page.Lots) != 3 || len(page.Closings) != 2 || page.Overview.Count != 2 || *page.Overview.Net != -50 || page.Calendar[reviewDay].Count != 2 {
		t.Fatalf("double counted: %+v", page)
	}
	auto := book.Select(tradeapp.Filter{Refs: map[string]bool{a.Members[0]: true}})
	if len(auto) != 1 || auto[0].Key != "group:"+a.ID || auto[0].Kind != "group" || auto[0].Partial || auto[0].Quantity != 2 || len(auto[0].Group.LotIDs) != 2 {
		t.Fatal("unexpected transaction", auto)
	}
	trades, err := s.analysisTrades(ctx, agent.Scope{}, false)
	if err != nil || len(trades) != 2 || !slices.ContainsFunc(trades, func(v agent.Transaction) bool { return v.Key == auto[0].Key && v.NetPnL == 100 }) {
		t.Fatal("agent", trades, err)
	}
	days, ok := tradeapp.Chart(auto, "SPY", "all", auto[0].Key, "", "")
	if !ok || len(days) != 3 || days[2].Sell.Quantity != 2 || len(days[2].Items) != 1 {
		t.Fatal("chart", days)
	}
	_, compat, err := s.groupedTradeSnapshot(ctx)
	if err != nil || len(compat) != 1 || compat[0].ID != a.ID || len(compat[0].LotIDs) != 2 {
		t.Fatal("compatibility", err, compat)
	}
	title, txt, rating := "上午退出", "一笔复盘", "B"
	groupCall(t, s, "PATCH", tradeapp.Edit{Scope: initial.Scope, Expected: expected(a.Group), GroupPatch: review.GroupPatch{Name: &title, Patch: review.Patch{Note: &txt, Rating: &rating, Tags: []review.Tag{{Kind: "repeat", Name: "计划内"}}}}}, 200)
	changeGroupNote(t, s, initial, a.Group, "过期", 409)
	d := read()
	if d.Groups[0].Name != title || d.Groups[0].Note != txt || d.Groups[0].Rating != rating || len(d.Groups[0].Tags) != 1 {
		t.Fatal(d.Groups[0].Group)
	}
	m := reviewMarks(t, s.db, a.Members[0])
	if m.Note == nil || *m.Note != txt || m.Rating != "B" || len(m.Tags) != 1 {
		t.Fatal("review lost", m)
	}
	var row tradeapp.Target
	for _, item := range d.Items {
		if item.Ref == a.Members[0] {
			row = item.Rows[0]
		}
	}
	tradeWrite(t, s, "PATCH", row.ID, `{"rating":"A"}`, 204, row.Token)
	changeGroupNote(t, s, d, d.Groups[0].Group, "过期", 409)
	d = read()
	if d.Groups[0].Rating != "A" {
		t.Fatal("exit mark out of sync")
	}
	merge := adjustment(d, []string{a.Members[0], d.Singles[0]})
	groupCall(t, s, "PUT", merge, 409)
	merge.Source = []tradeapp.Expected{expected(d.Groups[0].Group)}
	groupCall(t, s, "PUT", merge, 200)
	joined := read()
	if len(joined.Groups) != 1 || joined.Groups[0].Automatic || len(joined.Groups[0].LotIDs) != 3 || joined.TransactionCount != 1 || len(joined.History) != 0 || *joined.Groups[0].Net != -50 {
		t.Fatal("nested ownership", joined)
	}
	book, err = s.readBook(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	txns := book.Select(tradeapp.Filter{})
	if len(txns) != 1 || txns[0].Group.ID != joined.Groups[0].ID || len(txns[0].Group.LotIDs) != 3 || txns[0].Rating != "" || *txns[0].Net != -50 {
		t.Fatal("manual group", txns)
	}
	split := adjustment(joined)
	split.Source = []tradeapp.Expected{expected(joined.Groups[0].Group)}
	split.Keep = joined.Groups[0].Members
	groupCall(t, s, "PUT", split, 200)
	back := read()
	if back.TransactionCount != 2 || len(back.Groups) != 1 || !back.Groups[0].Automatic || !back.Groups[0].Kept || back.Groups[0].ID != a.ID || back.Groups[0].Note != txt || back.Groups[0].Rating != "A" || back.Groups[0].Name != title {
		t.Fatal("restore after split", back)
	}
	restore := adjustment(back)
	restore.Source = []tradeapp.Expected{expected(back.Groups[0].Group)}
	restore.Restore = back.Groups[0].Members
	groupCall(t, s, "PUT", restore, 200)
	if got := read(); len(got.Groups) != 1 || got.Groups[0].Kept || got.Groups[0].ID != a.ID {
		t.Fatal("restore suggestion", got)
	}
	t.Setenv("HUIKAN_REVIEW_GROUPS", "0")
	book, err = s.readBook(ctx, nil)
	if err != nil || len(book.Select(tradeapp.Filter{})) != 2 || book.Key(a.Members[0]) != a.Members[0] {
		t.Fatal("switch", err)
	}
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	tradeWrite(t, s, "DELETE", row.ID, "", 204, row.Token)
	left := read()
	if len(left.Groups) != 0 || left.TransactionCount != 2 || len(left.History) != 1 || reviewMarks(t, s.db, a.Members[0]).Rating != "A" {
		t.Fatal("shrink", left)
	}
	for _, i := range left.Items {
		if i.Ref == a.Members[0] {
			last := i.Rows[0]
			tradeWrite(t, s, "DELETE", last.ID, "", 204, last.Token)
		}
	}
	checkRowCount(t, s.db, "review_groups WHERE status='covered'", 0)
	if !reviewMarks(t, s.db, a.Members[0]).Empty() {
		t.Fatal("orphaned automatic review")
	}
}

func TestAutomaticGroupUpgrade(t *testing.T) {
	s := reviewFixture(t)
	putReviewLot(t, s, "first", "x", "A", reviewDay)
	putReviewLot(t, s, "second", "x", "", reviewDay)
	putReviewLot(t, s, "another", "y", "A", reviewDay)
	reviewExec(t, s, "INSERT INTO trade_ratings(is_closing,ref_id,rating) VALUES(1,'x','A')")
	reviewExec(t, s, "INSERT INTO closing_notes VALUES('x','原记录')")
	for range 2 {
		if err := initializeReview(s.db); err != nil {
			t.Fatal(err)
		}
	}
	d := getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 1 || !d.Groups[0].Automatic || d.Groups[0].Rating != "A" || d.Groups[0].Note != "原记录" || d.TransactionCount != 2 {
		t.Fatal(d)
	}
	checkRowCount(t, s.db, "review_groups", 1)
}

func TestAutomaticGroupSuggestion(t *testing.T) {
	s := reviewFixture(t)
	f := autoFills(t)
	f[0] = reviewFill(t, "o1", "20260303", "20260303;100000", "BUY", "O", "1")
	importReviewFills(t, s, 200, false, f...)
	d := getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 1 || !d.Groups[0].Automatic {
		t.Fatal(d)
	}
	id := d.Groups[0].ID
	changeGroupNote(t, s, d, d.Groups[0].Group, "原复盘", 200)
	bad := slices.Clone(f)
	bad[2].Source.TradeDate, bad[2].Item.Date = "20260303", "2026-03-03"
	if err := saveReviewArchive(s, "archive-secret", bad...); err != nil {
		t.Fatal(err)
	}
	if got := getReviewDay(t, s, reviewDay); len(got.Groups) != 0 {
		t.Fatal("date conflict", got)
	}
	if err := saveReviewArchive(s, "archive-secret", f...); err != nil {
		t.Fatal(err)
	}
	d = getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 1 || d.Groups[0].ID != id || d.Groups[0].Note != "原复盘" {
		t.Fatal("automatic group not restored on archive correction", d)
	}
	empty := positions.Snapshot{Account: "A", Date: reviewDay, Positions: map[string]positions.Position{}}
	if err := s.ingest().SavePositionReport(context.Background(), []positions.Snapshot{empty}, nil); err != nil {
		t.Fatal(err)
	}
	d = getReviewDay(t, s, reviewDay)
	if len(d.Suggestions) != 1 || len(d.Suggestions[0].Members) != 2 {
		t.Fatal("expected suggestion for two complete exits", d)
	}
	r := adjustment(d, d.Suggestions[0].Members)
	r.Source = []tradeapp.Expected{expected(d.Groups[0].Group)}
	r.Suggestion = d.Suggestions[0].ID
	groupCall(t, s, "PUT", r, 200)
	d = getReviewDay(t, s, reviewDay)
	if len(d.Groups) != 1 || d.Groups[0].Automatic || len(d.Groups[0].LotIDs) != 3 || d.TransactionCount != 1 {
		t.Fatal("suggestion did not replace auto group", d)
	}
}

func TestAutomaticGroupRollback(t *testing.T) {
	s := reviewFixture(t)
	reviewExec(t, s, "CREATE TRIGGER refuse_auto BEFORE INSERT ON review_groups BEGIN SELECT RAISE(ABORT,'test'); END")
	importReviewFills(t, s, 500, false, autoFills(t)...)
	for _, table := range []string{"trades", "review_groups", "review_group_members", "ibkr_import_history"} {
		checkRowCount(t, s.db, table, 0)
	}
}

func TestAutomaticGroupBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("requires Playwright")
	}
	s := reviewFixture(t)
	importReviewFills(t, s, 200, false, autoFills(t)...)
	server := chartBrowserServer(s, groupsPath)
	defer server.Close()
	if out, err := exec.Command(node, "automatic-group.browser.cjs", server.URL).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}
