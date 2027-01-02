package workbench

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"huikan/internal/agent"
	"huikan/internal/tradeapp"
)

func mixedAgent(t *testing.T) *service {
	t.Helper()
	s := reviewFixture(t)
	for i, id := range []string{"a", "b", "c", "d", "e", "f"} {
		x := reviewTrade(id)
		x.OpenDate = "2026-03-01"
		x.Entry = 3
		x.Exit = 3 + []float64{1, .5, -2, 1.8, -.3, 1.8}[i]
		if i == 0 {
			x.Asset = "QQQ"
			x.OpenDate = "2026-03-02"
		}
		if i == 1 {
			x.Side = "short"
			x.OptionType = "put"
		}
		if i == 5 {
			x.Date = "2026-03-05"
		}
		createReviewTrade(t, s, x)
	}
	d := getReviewDay(t, s, reviewDay)
	groupCall(t, s, "PUT", adjustment(d, []string{"trade:a", "trade:b"}, []string{"trade:c", "trade:d"}), 200)
	return s
}
func TestAgentGroupedScope(t *testing.T) {
	s := mixedAgent(t)
	ctx := context.Background()
	app := s.assistant(1)
	ask := func(q string) agent.Reply {
		t.Helper()
		v, err := app.Ask(ctx, agent.Input{Question: q, Today: reviewDay})
		if err != nil {
			t.Fatal(q, err)
		}
		return v
	}
	v := ask("今年亏损 Top10")
	if len(v.Keys) != 2 || v.Keys[0] != "trade:e" || math.Abs(v.Charts[0].PnL+30) > 1e-8 || math.Abs(v.Charts[1].PnL+20) > 1e-8 || !strings.HasPrefix(v.Keys[1], "group:") {
		t.Fatal(v)
	}
	v = ask("今年盈利 Top10")
	if len(v.Charts) != 1 || v.Charts[0].PnL != 50 || !v.Charts[0].Mixed || !slices.Equal(v.Charts[0].Assets, []string{"QQQ", "SPY"}) || len(v.Charts[0].OpenDates) != 2 {
		t.Fatal(v)
	}
	p := ask("今年 SPY Short Put 亏损 Top10")
	if len(p.Charts) != 1 || p.Keys[0] != v.Keys[0] || !p.Charts[0].Partial || p.Charts[0].PnL != -50 || len(p.Charts[0].Assets) != 1 {
		t.Fatal(p)
	}
	if len(ask("今年 SPY Short Put 盈利 Top10").Keys) != 0 {
		t.Fatal("filter applied before projection")
	}
	in := agent.Input{Question: "今年 SPY Short Put 亏损 Top10", Op: "ask"}
	issueReceipt(ctx, in, &p)
	receipt, ok := lookupReceipt(ctx, p.Proof, nil)
	if !ok {
		t.Fatal("missing receipt")
	}
	b, err := s.readBook(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := receipt.selectRows(b, tradeapp.Filter{})
	if !ok || len(rows) != 1 || !rows[0].Partial || *rows[0].Net != -50 || rows[0].Group != nil || len(rows[0].ClosingRefs) != 1 {
		t.Fatal(rows)
	}
	if rows, ok = receipt.selectRows(b, tradeapp.Filter{Side: "long"}); !ok || len(rows) != 0 {
		t.Fatal("range widened")
	}
	saved, err := app.Append(ctx, agent.Input{Question: in.Question, Answer: p.Text, Scope: p.Scope, Charts: p.Charts})
	if err != nil {
		t.Fatal(err)
	}
	card := agent.Input{Thread: saved.Thread, ID: saved.ID, Position: 1, Target: "locate"}
	d := getReviewDay(t, s, reviewDay)
	var g = d.Groups[0].Group
	if !slices.Contains(g.Members, "trade:a") {
		g = d.Groups[1].Group
	}
	changeGroupNote(t, s, d, g, "private-note", 200)
	if out, err := app.OpenCard(ctx, card); err != nil || out.PnL != -50 || !out.Charts[0].Partial {
		t.Fatal(err, out)
	}
	// Remove an out-of-scope member, replace it with an economically identical lot.
	a := reviewTrade("replacement")
	a.Asset = "QQQ"
	a.OpenDate = "2026-03-02"
	a.Entry = 3
	a.Exit = 4
	createReviewTrade(t, s, a)
	d = getReviewDay(t, s, reviewDay)
	for _, x := range d.Groups {
		if x.ID == g.ID {
			g = x.Group
		}
	}
	cmd := adjustment(d, []string{"trade:b", "trade:replacement"})
	cmd.Groups[0].ID = g.ID
	cmd.Keep = []string{"trade:a"}
	cmd.Source = []tradeapp.Expected{expected(g)}
	groupCall(t, s, "PUT", cmd, 200)
	if _, err := app.OpenCard(ctx, card); err == nil {
		t.Fatal("same net accepted after member replacement")
	}
	if _, err := app.Ask(ctx, agent.Input{Thread: saved.Thread, Question: "打开第一笔", Today: reviewDay}); err == nil {
		t.Fatal("stale follow-up")
	}
	t.Setenv("HUIKAN_REVIEW_GROUPS", "0")
	if z := ask("今年亏损 Top10"); z.Keys[0] != "trade:c" || z.Charts[0].PnL != -200 {
		t.Fatal(z)
	}
}
func TestAgentTradeReceipt(t *testing.T) {
	s := mixedAgent(t)
	u := identity{ID: 1, Admin: true, Available: true}
	call := func(owner int64, path string, in any, want int) []byte {
		t.Helper()
		u.ID = owner
		ctx := context.WithValue(context.WithValue(context.Background(), workspaceIdentity{}, u), sessionUserKey{}, owner)
		r := httptest.NewRequest("POST", path, strings.NewReader(reviewJSON(t, in))).WithContext(ctx)
		r.Header.Set("Origin", "http://example.com")
		r.Header.Set("X-Workspace", u.Scope())
		r.Header.Set("Content-Type", "application/json")
		if path == tradeViewPath {
			b, e := s.readBook(ctx, nil)
			if e != nil {
				t.Fatal(e)
			}
			r.Header.Set("X-Trade-Snapshot", b.token)
		}
		w := httptest.NewRecorder()
		s.handleAPI(w, r)
		if w.Code != want {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	const path = "/api/agent"
	q := agent.Input{Op: "ask", Question: "今年亏损 Top10", Today: reviewDay}
	var r agent.Reply
	if json.Unmarshal(call(1, path, q, 200), &r) != nil || len(r.Charts) != 2 || r.Proof == "" {
		t.Fatal(r)
	}
	exact := viewRequest{Mode: "exact", Proof: r.Proof}
	call(2, tradeViewPath, exact, 409)
	var page tradePage
	if json.Unmarshal(call(1, tradeViewPath, exact, 200), &page) != nil || len(page.Transactions) != 2 || page.Transactions[0].Key != r.Keys[0] || page.Transactions[1].Key != r.Keys[1] {
		t.Fatal(page)
	}
	in := agent.Input{Op: "append", Question: q.Question, Answer: r.Text, Scope: r.Scope, Charts: r.Charts}
	call(1, path, in, 422)
	in.Proof = r.Proof
	call(2, path, in, 422)
	bad := in
	bad.Question += "？"
	call(1, path, bad, 422)
	slices.Reverse(in.Charts)
	call(1, path, in, 422)
	slices.Reverse(in.Charts)
	in.Charts[0].Stamp = "changed"
	call(1, path, in, 422)
	in.Charts[0].Stamp = r.Scope.Stamps[0]
	var saved agent.SavedTurn
	if json.Unmarshal(call(1, path, in, 200), &saved) != nil || saved.ID == 0 {
		t.Fatal(saved)
	}
	call(1, path, in, 422)
	var raw []byte
	if err := s.db.QueryRow("SELECT body FROM agent_turn_cards WHERE turn=?", saved.ID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var old struct{ Items []agent.ChartItem }
	if json.Unmarshal(raw, &old) != nil || len(old.Items) != 0 {
		t.Fatal("downgrade exposed group items")
	}
	if err := s.db.QueryRow("SELECT body FROM agent_scopes WHERE thread=?", saved.Thread).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var oldScope agent.Scope
	if json.Unmarshal(raw, &oldScope) != nil || len(oldScope.Keys) != 0 {
		t.Fatal("downgrade exposed group keys")
	}
	if json.Unmarshal(call(1, path, q, 200), &r) != nil {
		t.Fatal("ask")
	}
	receipts.Lock()
	expired := receipts.byID[r.Proof]
	expired.until = time.Now().Add(-time.Minute)
	receipts.byID[r.Proof] = expired
	receipts.Unlock()
	in.Proof = r.Proof
	call(1, path, in, 422)
	call(1, tradeViewPath, viewRequest{Mode: "exact", Proof: r.Proof}, 409)
}

func TestTradeHistoryCompatibility(t *testing.T) {
	ctx := context.Background()
	s := reviewFixture(t)
	x := reviewTrade("a")
	x.OpenDate = "2026-03-03"
	token := createReviewTrade(t, s, x)
	app := s.assistant(1)
	ask, e := app.Ask(ctx, agent.Input{Today: reviewDay, Question: "今年盈利 Top1"})
	if e != nil || len(ask.Charts) != 1 {
		t.Fatal(ask, e)
	}
	first, e := app.Append(ctx, agent.Input{Question: "今年盈利 Top1", Answer: ask.Text, Scope: ask.Scope, Charts: ask.Charts})
	if e != nil {
		t.Fatal(e)
	}
	legacy, e := app.Append(ctx, agent.Input{Question: "旧消息", Answer: "保留正文", Scope: ask.Scope})
	if e != nil {
		t.Fatal(e)
	}
	old := `{"Account":"","Items":[{"Key":"trade:a","Asset":"SPY","Date":"2026-03-04","Side":"long","OptionType":"call","Expiration":"2026-04-17","OpenDates":["2026-03-03"],"Strike":500,"Quantity":1,"PnL":100}]}`
	reviewExec(t, s, "INSERT INTO agent_turn_cards(turn,body) VALUES(?,?)", legacy.ID, old)
	reviewExec(t, s, "UPDATE agent_scopes SET body=? WHERE thread=?", `{"Keys":["trade:a"],"From":"2026-03-01","To":"2026-03-04"}`, legacy.Thread)
	if r, e := app.SavedScope(ctx, legacy.Thread); e != nil || len(r.Keys) != 1 || r.From != "2026-03-01" {
		t.Fatal(r, e)
	}
	if _, e = app.Ask(ctx, agent.Input{Question: "打开第一笔", Thread: legacy.Thread, Today: reviewDay}); e == nil {
		t.Fatal("unverifiable previous order was reused")
	}
	y := reviewTrade("b")
	createReviewTrade(t, s, y)
	d := getReviewDay(t, s, reviewDay)
	groupCall(t, s, "PUT", adjustment(d, d.Singles), 200)
	card := func(saved agent.SavedTurn, valid bool) {
		t.Helper()
		v, e := s.assistant(1).OpenCard(ctx, agent.Input{ID: saved.ID, Thread: saved.Thread, Target: "chart", Position: 1})
		if (e == nil) != valid || valid && (v.PnL != 100 || v.Keys[0] != "trade:a" || v.Original != (saved == legacy)) {
			t.Fatal(v, e)
		}
	}
	card(first, false)
	card(legacy, true)
	t.Setenv("HUIKAN_REVIEW_GROUPS", "0")
	card(first, true)
	t.Setenv("HUIKAN_REVIEW_GROUPS", "1")
	card(first, false)
	tradeWrite(t, s, "DELETE", "a", "", 204, token)
	createReviewTrade(t, s, x)
	card(first, false)
	card(legacy, false)
	history, e := s.assistant(1).History(ctx, legacy.Thread, 1)
	if e != nil || len(history) != 1 || history[0].Answer != "保留正文" || len(history[0].Charts) != 1 {
		t.Fatal(e, history)
	}
}

func TestTransactionAnalysisParity(t *testing.T) {
	s := mixedAgent(t)
	ctx := context.Background()
	var samples []agent.ReviewSample
	app := agent.New(s.db, 1, agent.Options{Transactions: s.analysisTrades, Review: func(_ context.Context, rows []agent.ReviewSample) (string, error) {
		samples = rows
		return "离线完成", nil
	}})
	for _, tc := range []struct {
		query string
		want  int
		net   float64
	}{
		{"trade-review 今年 SPY Short Put", 1, -50},
		{"trade-review 今年", 3, 0},
		{"trade-review 今年 TSLA", 0, 0},
	} {
		samples = nil
		_, err := app.Ask(ctx, agent.Input{Question: tc.query, Today: reviewDay})
		if err != nil || len(samples) != tc.want {
			t.Fatal(tc, err, samples)
		}
		var net float64
		for _, v := range samples {
			net += v.PnL
			if v.PnL == 50 && (v.ByAsset["SPY"] != -50 || v.ByAsset["QQQ"] != 100 || v.BySide["short"] != -50) {
				t.Fatal(v)
			}
		}
		if math.Abs(net-tc.net) > 1e-8 {
			t.Fatal(tc, net)
		}
	}
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	round := 0
	deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		round++
		body, _ := io.ReadAll(r.Body)
		for _, secret := range []string{"trade:a", "trade:b", "group:", "closingRefs", "tradeTarget", "Stamp", "reviewNote", "workspaceKey", "ignore-this-search"} {
			if strings.Contains(string(body), secret) {
				t.Fatalf("private evidence in model request: %s", secret)
			}
		}
		data := deepSeekTestEvents(`{"choices":[{"delta":{"content":"核对完成"},"finish_reason":"stop"}]}`)
		if round == 1 {
			data = deepSeekTestEvents(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"search_trades","arguments":"{\"sort\":\"largest_loss\",\"asset\":\"SPY\"}"}}]},"finish_reason":"tool_calls"}]}`)
		} else if !strings.Contains(string(body), "-50") || strings.Contains(string(body), "QQQ") {
			t.Fatal("incorrect partial evidence")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
	})}
	out, err := s.assistant(1).Ask(ctx, agent.Input{Question: "请解释近一年 SPY Short Put 亏损 Top2", Today: reviewDay, Consent: true})
	if err != nil || round != 2 || len(out.Charts) != 1 || !out.Charts[0].Partial || out.Charts[0].PnL != -50 {
		t.Fatal(out, err, round)
	}
}
