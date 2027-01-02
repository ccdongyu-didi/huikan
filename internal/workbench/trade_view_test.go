package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/agent"
	"huikan/internal/ledger"
	"huikan/internal/tradeapp"
)

func TestTradeView(t *testing.T) { checkTradeView(t, reviewFixture(t)) }
func TestMySQLTradeView(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("trade_view")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkTradeView(t, &service{db: db})
}
func checkTradeView(t *testing.T, s *service) {
	t.Helper()
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	u := identity{ID: 1, Admin: true, Available: true}
	call := func(query, body, snap string, status int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		req := httptest.NewRequest(method, tradeViewPath+query, strings.NewReader(body))
		req = req.WithContext(context.WithValue(req.Context(), workspaceIdentity{}, u))
		req.Header.Set("X-Workspace", u.Scope())
		req.Header.Set("Origin", "http://example.com")
		req.Header.Set("Content-Type", "application/json")
		if snap != "" {
			req.Header.Set("X-Trade-Snapshot", snap)
		}
		w := httptest.NewRecorder()
		s.handleAPI(w, req)
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), "archive-secret") {
			t.Fatal(w.Code, w.Body)
		}
		return w.Body.String()
	}
	read := func(body, snap string, count int) tradePage {
		t.Helper()
		var p tradePage
		if err := json.Unmarshal([]byte(call("", body, snap, 200)), &p); err != nil || len(p.Transactions) != count || p.Version != 1 || p.Snapshot == "" || p.Lots == nil || p.Closings == nil {
			t.Fatal(err, count, p)
		}
		return p
	}
	if empty := read("", "", 0); empty.Calendar == nil || empty.Overview == nil || empty.Overview.Count != 0 {
		t.Fatal("empty full snapshot must carry empty calendar and statistics")
	}
	seedReviewCycle(t, s)
	old := read("", "", 4)
	day := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	g := day.Groups[0]
	p := read("", "", 2)
	if day.TransactionCount != 2 || p.Overview == nil || p.Overview.Count != 2 || *p.Overview.WinRate != .5 || p.Calendar[reviewDay].Count != 2 || math.Abs(*p.Summary.Net-*old.Summary.Net) > 1e-9 {
		t.Fatal(day.TransactionCount, p.Overview.Count, *p.Overview.WinRate, p.Calendar[reviewDay].Count, *p.Summary.Net, *old.Summary.Net)
	}
	subset := func(refs []string) string { return reviewJSON(t, viewRequest{Mode: "subset", Refs: refs}) }
	req := subset(g.Members[:2])
	call("", req, old.Snapshot, 409)
	part := read(req, p.Snapshot, 1)
	v := part.Transactions[0]
	if !v.Partial || v.Group != nil || v.Key != "group:"+g.ID || len(part.Lots) != 2 || len(part.Closings) != 2 || part.Lots[0].TradeTarget != "" || part.Calendar != nil || part.Overview != nil {
		t.Fatal(part)
	}
	whole := read(subset(g.Members), p.Snapshot, 1)
	if whole.Transactions[0].Partial || math.Abs(*whole.Transactions[0].Net-*g.Net) > 1e-9 {
		t.Fatal(whole)
	}
	read(subset([]string{}), p.Snapshot, 0)
	call("", subset([]string{"close:wrong"}), p.Snapshot, 409)
	call("", subset([]string{g.Members[0], g.Members[0]}), p.Snapshot, 400)
	call("", subset([]string{strings.Repeat("a", 1<<20)}), p.Snapshot, 413)
	call("", "{}", p.Snapshot, 400)
	call("", reviewJSON(t, viewRequest{Mode: "exact", Proof: "client-controlled"}), p.Snapshot, 409)
	call("", `{"mode":"exact","proof":"fake","keys":["group:x"]}`, p.Snapshot, 400)
	call("?result=win", "", "", 400)
	call("?part=chart&symbol=SPY&focus=group:"+g.ID, "", p.Snapshot, 200)
	call("?from=bad", "", p.Snapshot, 400)
	dd := call("?part=drawdown&from="+reviewDay+"&to="+reviewDay+"&account=A", "", p.Snapshot, 200)
	var scope tradePage
	if json.Unmarshal([]byte(dd), &scope) != nil || scope.Drawdown == nil || len(scope.Transactions) != 2 {
		t.Fatal(dd)
	}
	t.Setenv("HUIKAN_REVIEW_GROUPS", "0")
	read("", "", 4)
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	read("", "", 2)
	if !memberAllowed(tradeViewPath, "GET", true) || memberAllowed(tradeViewPath, "POST", true) || memberAllowed(tradeViewPath, "PUT", false) {
		t.Fatal("whitelist")
	}
	for _, head := range [][]string{nil, {"2-false"}, {u.Scope(), u.Scope()}} {
		r := httptest.NewRequest("GET", tradeViewPath, nil)
		r = r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, u))
		for _, h := range head {
			r.Header.Add("X-Workspace", h)
		}
		rec := httptest.NewRecorder()
		s.handleAPI(rec, r)
		if rec.Code < 400 {
			t.Fatal(head)
		}
	}
	if !strings.Contains(t.Name(), "MySQL") {
		// More than a typical IN-list batch and well beyond one page.
		var refs []string
		for i := 0; i < 520; i++ {
			x := reviewTrade(fmt.Sprintf("day-%d", i))
			if _, err := ledger.Insert(context.Background(), s.db, x); err != nil {
				t.Fatal(err)
			}
			refs = append(refs, "trade:"+x.ID)
		}
		fresh := read("", "", 522)
		subsetPage := read(subset(refs), fresh.Snapshot, 520)
		if len(subsetPage.Closings) != 520 || len(subsetPage.Lots) != 520 {
			t.Fatal("subset truncated")
		}
		reviewExec(t, s, "UPDATE review_group_state SET revision=0 WHERE scope_key='archive'")
		call("", "", "", 503)
		reviewExec(t, s, "UPDATE review_group_state SET revision=1 WHERE scope_key='archive'")
		reviewExec(t, s, "DELETE FROM trades WHERE ibkr_close_id=?", strings.TrimPrefix(g.Members[0], "close:"))
		call("", "", "", 409)
	}
}
func TestTradeStatisticsEdgeCases(t *testing.T) {
	var rows []*tradeapp.Transaction
	for i := range 4 {
		u := &tradeapp.Transaction{}
		if i != 3 {
			n := []float64{100, -40, 0}[i]
			u.Net = &n
			u.Known = &n
		} else {
			u.Known = new(float64)
			*u.Known = 20
		}
		rows = append(rows, u)
	}
	stats := tradeapp.Stats(rows)
	if stats.Net != nil || *stats.Subtotal != 80 || *stats.WinRate != 1.0/3 || *stats.Ratio != 2.5 || stats.Flat != 1 || stats.Missing != 1 || tradeapp.Stats(nil).WinRate != nil || !tradeapp.Stats(rows[:1]).Infinite || *tradeapp.Stats(rows[1:2]).Ratio != 0 {
		t.Fatal(stats)
	}
}

func TestTradeViewConcurrent(t *testing.T) { checkTradeViewConcurrent(t, reviewFixture(t), 1) }
func TestMySQLTradeViewConcurrent(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("trade_concurrent")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkTradeViewConcurrent(t, &service{db: db}, 2)
}
func checkTradeViewConcurrent(t *testing.T, s *service, connections int) {
	t.Helper()
	s.db.SetMaxOpenConns(1)
	fills := seedReviewCycle(t, s)
	d := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	g := d.Groups[0].Group
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	read := func() error {
		b, err := s.readBook(ctx, nil)
		if err != nil {
			return err
		}
		p := b.page(b.Select(tradeapp.Filter{}), true)
		if len(p.Lots) != 4 || len(p.Closings) != 4 || p.Summary.Net == nil || math.Abs(*p.Summary.Net+60) > 1e-8 {
			return fmt.Errorf("invalid snapshot: %+v", p.Summary)
		}
		for _, u := range p.Transactions {
			if u.Group == nil {
				continue
			}
			if u.Group.ID != g.ID || u.Partial || len(u.ClosingRefs)+len(p.Transactions) != 5 || u.Net == nil || (len(u.ClosingRefs) == 3 && math.Abs(*u.Net-360) > 1e-8) || (len(u.ClosingRefs) == 2 && math.Abs(*u.Net-300) > 1e-8) {
				return fmt.Errorf("inconsistent group: %+v", u)
			}
			return nil
		}
		return fmt.Errorf("no active group")
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
	s.db.SetMaxOpenConns(connections)
	done := make(chan error, 1)
	go func() {
		for i := 0; i < 36; i++ {
			if err := read(); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	split := adjustment(d, g.Members[:2])
	split.Groups[0].ID = g.ID
	split.Keep = g.Members[2:]
	split.Source = []tradeapp.Expected{expected(g)}
	groupCall(t, s, "PUT", split, 200)
	importReviewFills(t, s, 200, false, fills...)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := read(); err != nil {
		t.Fatal(err)
	}
}

func TestTradeViewRestartAndRollback(t *testing.T) {
	path := filepath.Join(t.TempDir(), "restart.db")
	ctx := context.Background()
	open := func(mode string) *service {
		t.Helper()
		t.Setenv("HUIKAN_REVIEW_GROUPS", mode)
		db, err := openDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return &service{db: db}
	}
	s := open("1")
	seedReviewCycle(t, s)
	reviewExec(t, s, "INSERT INTO ibkr_daily_nav VALUES('A',?,'USD',10800,'fixture')", reviewDay)
	reviewExec(t, s, "INSERT INTO risk_budgets VALUES('A','USD',980000)")
	facts := func() string {
		t.Helper()
		var position string
		var equity float64
		var floor int
		if err := s.db.QueryRow("SELECT p.payload,n.nav,r.floor_cents FROM pmcc_position_days p JOIN ibkr_daily_nav n ON p.account=n.account AND p.report_date=n.report_date JOIN risk_budgets r ON r.account=p.account AND r.currency=n.currency").Scan(&position, &equity, &floor); err != nil {
			t.Fatal(err)
		}
		b, err := s.readBook(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		return reviewJSON(t, []any{b.Facts, position, equity, floor})
	}
	original := facts()
	d := acceptReview(t, s, getReviewDay(t, s, reviewDay))
	g := d.Groups[0].Group
	changeGroupNote(t, s, d, g, "复盘已确认", 200)
	ask := agent.Input{Question: "全部历史盈利 Top1", Today: reviewDay}
	v, err := s.assistant(1).Ask(ctx, ask)
	if err != nil || len(v.Keys) != 1 || v.Keys[0] != "group:"+g.ID {
		t.Fatal(v, err)
	}
	turn, err := s.assistant(1).Append(ctx, agent.Input{Question: ask.Question, Answer: v.Text, Charts: v.Charts, Scope: v.Scope})
	if err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"1", "0", "1"} {
		if err := s.db.Close(); err != nil {
			t.Fatal(err)
		}
		s = open(flag)
		b, e := s.readBook(ctx, nil)
		if e != nil {
			t.Fatal(e)
		}
		rows := b.Select(tradeapp.Filter{})
		n := 2
		if flag == "0" {
			n = 4
		}
		p := b.page(rows, true)
		if len(rows) != n || math.Abs(*p.Summary.Net+60) > 1e-8 || facts() != original {
			t.Fatal(flag, "changed facts")
		}
		history, e := s.assistant(1).History(ctx, turn.Thread, 1)
		if e != nil || len(history) != 1 || history[0].Answer != v.Text {
			t.Fatal(flag, e)
		}
		_, e = s.assistant(1).OpenCard(ctx, agent.Input{ID: turn.ID, Thread: turn.Thread, Position: 1, Target: "locate"})
		if (e == nil) != (flag == "1") {
			t.Fatal(flag, e)
		}
		if flag == "1" {
			restored := getReviewDay(t, s, reviewDay)
			if restored.Groups[0].ID != g.ID || restored.Groups[0].Note != "复盘已确认" {
				t.Fatal("lost review")
			}
		}
	}
}
