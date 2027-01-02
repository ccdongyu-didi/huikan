package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/positions"
	"huikan/internal/tradeapp"
)

func TestReviewSuggestionEvidence(t *testing.T) {
	s := reviewFixture(t)
	fills := []ingestion.Fill{
		reviewFill(t, "start", "20260303", "20260303;100000", "BUY", "O", "8"),
		reviewFill(t, "prior", "20260303", "20260303;130000", "SELL", "C", "1"),
		reviewFill(t, "a", "20260304", "20260304;100000", "SELL", "C", "1"),
		reviewFill(t, "b", "20260304", "20260304;110000", "SELL", "C", "1"),
		reviewFill(t, "c", "20260304", "20260304;120000", "SELL", "C", "1"),
		reviewFill(t, "d", "20260304", "20260304;121000", "SELL", "C", "1"),
		reviewFill(t, "second", "20260304", "20260304;130000", "BUY", "O", "1"),
		reviewFill(t, "last", "20260304", "20260304;140000", "SELL", "C", "1"),
	}
	for n := 6; n <= 7; n++ {
		fills[n].Source.Contract = "another"
		fills[n].Source.Strike = "510"
		fills[n].Item.Strike = 510
	}
	importReviewFills(t, s, 200, false, fills...)
	d := getReviewDay(t, s, reviewDay)
	if len(d.Items) != 5 || len(d.Suggestions) > 0 || d.Items[0].Source != "ledger_only" {
		t.Fatal(d)
	}
	if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
		t.Fatal(err)
	}
	d = getReviewDay(t, s, reviewDay)
	if len(d.Suggestions) > 0 || d.Items[0].Reason == "" {
		t.Fatal(d)
	}
	snapshot := func(q float64) {
		day := positions.Snapshot{Account: "A", Date: reviewDay, Positions: map[string]positions.Position{"42": {Multiplier: 100, Quantity: q}}}
		if err := s.ingest().SavePositionReport(context.Background(), []positions.Snapshot{day}, nil); err != nil {
			t.Fatal(err)
		}
	}
	snapshot(3)
	d = getReviewDay(t, s, reviewDay)
	if len(d.Suggestions) != 1 || d.Suggestions[0].Through != reviewDay || d.Suggestions[0].Status != "open" || len(d.Suggestions[0].Members) != 4 {
		t.Fatal(reviewJSON(t, d))
	}
	refs := d.Suggestions[0].Members
	if !slices.Equal(refs, d.Singles[:4]) {
		t.Fatal("mixed contract or cross-day suggestion", d)
	}
	if prev := getReviewDay(t, s, "2026-03-03"); len(prev.Singles) != 1 || len(prev.Suggestions) != 0 {
		t.Fatal(prev)
	}
	early := adjustment(d, refs)
	early.Suggestion = d.Suggestions[0].ID
	snapshot(4)
	now := getReviewDay(t, s, reviewDay)
	if len(now.Suggestions) != 0 || now.Version != d.Version {
		t.Fatal(now)
	}
	groupCall(t, s, "PUT", early, 409)
	snapshot(3)
	again := getReviewDay(t, s, reviewDay)
	if len(again.Suggestions) != 1 || again.Suggestions[0].ID != early.Suggestion {
		t.Fatal(again)
	}
	keep := adjustment(again)
	keep.Keep = refs[:1]
	groupCall(t, s, "PUT", keep, 200)
	again = getReviewDay(t, s, reviewDay)
	if len(again.Suggestions) != 1 || !slices.Equal(again.Suggestions[0].Members, refs[1:]) {
		t.Fatal(again)
	}
	groupCall(t, s, "PUT", adjustment(again, []string{refs[1], d.Singles[4]}), 200)
	again = getReviewDay(t, s, reviewDay)
	if len(again.Suggestions) != 1 || !slices.Equal(again.Suggestions[0].Members, refs[2:]) {
		t.Fatal(again)
	}
	// A removed required lot invalidates the entire still-open cycle.
	r := d.Items[0].Rows[0]
	tradeWrite(t, s, "DELETE", r.ID, "", 204, r.Token)
	if got := getReviewDay(t, s, reviewDay); len(got.Suggestions) != 0 {
		t.Fatal("missing fact ignored", got)
	}
}

func TestReviewReadOnly(t *testing.T) {
	s := reviewFixture(t)
	seedReviewCycle(t, s)
	reviewExec(t, s, "PRAGMA query_only=ON")
	d := getReviewDay(t, s, reviewDay)
	if len(d.Items) != 4 || len(d.Suggestions) != 1 {
		t.Fatal(d)
	}
	u := identity{ID: 1, Admin: true, Available: true}
	ctx, cancel := context.WithDeadline(context.WithValue(context.Background(), workspaceIdentity{}, u), time.Now().Add(-time.Second))
	defer cancel()
	req := httptest.NewRequest("GET", groupsPath+"?date="+reviewDay, nil).WithContext(ctx)
	req.Header.Set("X-Workspace", u.Scope())
	w := httptest.NewRecorder()
	s.handleAPI(w, req)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "刷新重试") {
		t.Fatalf("timeout: %d %s", w.Code, w.Body)
	}
	reviewExec(t, s, "PRAGMA query_only=OFF")
	reviewExec(t, s, "UPDATE review_group_state SET revision=0 WHERE scope_key='archive'")
	groupCall(t, s, "GET", "date="+reviewDay, 503)
	reviewExec(t, s, "UPDATE review_group_state SET revision=1 WHERE scope_key='archive'")
	reviewExec(t, s, "DROP TABLE ibkr_trade_execution_refs")
	groupCall(t, s, "GET", "date="+reviewDay, 500)
}

func TestMySQLReviewHighFrequency(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("frequency")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	if err := initializeReview(db); err != nil {
		t.Fatal(err)
	}
	s := &service{db: db}
	const n = 520
	fills := []ingestion.Fill{reviewFill(t, "start", "20260303", "20260303;150000", "BUY", "O", fmt.Sprint(n))}
	first, _ := time.Parse("20060102;150405", "20260304;100000")
	for i := 0; i < n; i++ {
		clock := first.Add(time.Duration(i) * time.Second).Format("20060102;150405")
		fills = append(fills, reviewFill(t, fmt.Sprint(10000+i), "20260304", clock, "SELL", "C", "1"))
	}
	importReviewFills(t, s, 200, false, fills...)
	if err := saveReviewArchive(s, "archive-secret", fills...); err != nil {
		t.Fatal(err)
	}
	if err := s.ingest().SavePositionReport(context.Background(), []positions.Snapshot{{Account: "A", Date: reviewDay, Positions: map[string]positions.Position{}}}, nil); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		var name string
		var v int
		if err := db.QueryRow("SHOW SESSION STATUS LIKE 'Com_select'").Scan(&name, &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	before := count()
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	start := time.Now()
	d, err := s.trading().Day(ctx, tradeapp.Scope{Date: reviewDay})
	if err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	reads := count() - before
	t.Logf("%d same-contract closings, %d SELECTs, %v", n, reads, elapsed.Round(time.Millisecond))
	if len(d.Items) != n || len(d.Suggestions) != 1 || len(d.Suggestions[0].Members) != n || reads < 1 || reads > 30 {
		t.Fatal("history re-read per closing or incomplete result")
	}
	if d.Items[0].Ref != "close:"+ledger.CloseKey("A", "10000") {
		t.Fatal(d.Items[0].Ref)
	}
	measure := func(label string, fn func() any) {
		runtime.GC()
		var m0, m1 runtime.MemStats
		before := count()
		runtime.ReadMemStats(&m0)
		start := time.Now()
		raw, e := json.Marshal(fn())
		if e != nil {
			t.Fatal(e)
		}
		duration := time.Since(start)
		runtime.ReadMemStats(&m1)
		reads := count() - before
		t.Logf("%s: %d SELECTs, %d bytes, %d allocated bytes, %v", label, reads, len(raw), m1.TotalAlloc-m0.TotalAlloc, duration.Round(time.Microsecond))
		if reads < 1 || reads > 12 {
			t.Fatal("unexpected SELECT count", reads)
		}
	}
	all := acceptReview(t, s, d)
	if len(all.Groups) != 1 {
		t.Fatal(len(all.Groups))
	}
	measure("original", func() any {
		rows, groups, e := s.groupedTradeSnapshot(ctx)
		if e != nil || len(rows) != n || len(groups) != 1 {
			t.Fatal(e)
		}
		s.preparePageRows(rows)
		return map[string]any{"trades": rows, "groups": groups}
	})
	measure("trade-view", func() any {
		b, e := s.readBook(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		page := b.page(b.Select(tradeapp.Filter{}), true)
		if len(page.Transactions) != 1 || len(page.Closings) != n || len(page.Lots) != n || len(page.Transactions[0].ClosingRefs) != n {
			t.Fatal("truncated or duplicated projection")
		}
		return page
	})
	measure("chart", func() any {
		b, e := s.readBook(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		days, ok := tradeapp.Chart(b.Select(tradeapp.Filter{}), d.Items[0].Asset, "all", "", "", "")
		if !ok || len(days) != 2 || days[0].Buy.Quantity != n || days[1].Sell.Quantity != n || len(days[0].Buy.Fills) != 1 || len(days[1].Sell.Fills) != n {
			t.Fatal("shared opening allocation")
		}
		return map[string]any{"days": days, "schemaVersion": 1, "snapshot": b.token}
	})
}
