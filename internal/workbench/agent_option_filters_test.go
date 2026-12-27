package workbench

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"huikan/internal/agent"
)

func optionFixture(t *testing.T) *service {
	t.Helper()
	s := rankingFixture(t)
	_, err := s.db.Exec(`DELETE FROM trades WHERE id>'demo-05';
 UPDATE trades SET asset='SPY',trade_date='2026-11-01',entry=10,exit=1;
 UPDATE trades SET option_type='put' WHERE id IN ('demo-01','demo-03','demo-04','demo-05');
 UPDATE trades SET side='short',entry=1,exit=5 WHERE id>='demo-02';
 UPDATE trades SET exit=4 WHERE id='demo-04';
 UPDATE trades SET asset='QQQ',exit=20 WHERE id='demo-05';`)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestAgentOptionFilters(t *testing.T) {
	s := optionFixture(t)
	for _, tc := range []struct {
		q, side, right string
		count          int
	}{
		{"LONG CALL", "long", "call", 1}, {"Long Put", "long", "put", 1}, {"Short Call", "short", "call", 1}, {"SHORT PUT", "short", "put", 2},
		{"long", "long", "", 2}, {"Short", "short", "", 3}, {"做多", "long", "", 2}, {"空头", "short", "", 3},
		{"买入开仓", "long", "", 2}, {"卖出开仓", "short", "", 3}, {"买方", "long", "", 2}, {"卖方", "short", "", 3},
		{"看涨期权", "", "call", 2}, {"认沽期权", "", "put", 3}, {"PUT", "", "put", 3}, {"call", "", "call", 2},
		{"买入看跌期权", "long", "put", 1}, {"卖出看涨期权", "short", "call", 1}, {"Sell Put", "short", "put", 2}, {"Buy Call", "long", "call", 1},
	} {
		q := "近一年 " + tc.q + " SPY 亏损 Top10"
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Today: "2026-12-22", Question: q})
		if err != nil || out.Scope == nil || out.Scope.Side != tc.side || out.Scope.OptionType != tc.right || out.Scope.Asset != "SPY" || len(out.Charts) != tc.count || out.Matched != tc.count || out.Action != "" {
			t.Fatalf("%s: %+v %v", q, out, err)
		}
		for _, card := range out.Charts {
			if tc.side != "" && card.Side != tc.side || tc.right != "" && card.OptionType != tc.right || card.Asset != "SPY" {
				t.Fatal(q, card)
			}
		}
	}
}

func TestAgentOptionActions(t *testing.T) {
	s := optionFixture(t)
	in := agent.Input{Today: "2026-12-22", Question: "在交易记录中筛选近一年 SPY Short Put 亏损Top2", Page: []byte(`{"side":"long"}`)}
	ask := func(q string) agent.Reply {
		in.Question = q
		out, err := s.assistant(1).Ask(context.Background(), in)
		if err != nil {
			t.Fatal(q, err)
		}
		return out
	}
	out := ask(in.Question)
	if out.Action != "trades" || out.Matched != 2 || out.Charts[0].PnL != -401 || out.Charts[1].PnL != -301 || !strings.Contains(out.Text, "Short") || !strings.Contains(out.Text, "Put") {
		t.Fatal(out)
	}
	in.Scope = out.Scope
	in.Page = nil
	if next := ask("打开其中第二笔"); len(next.Charts) != 1 || next.Keys[0] != out.Keys[1] {
		t.Fatal(next)
	}
	if next := ask("其中亏损最大的交易"); len(next.Charts) != 1 || next.Keys[0] != out.Keys[0] {
		t.Fatal(next)
	}
	if v := ask("近半年哪个标的的 Short Put 亏损最多"); v.Scope.Asset != "QQQ" || v.PnL != -1901 {
		t.Fatal(v)
	}
	if v := ask("查看近半年 SPY Short Put 交易记录"); v.Action != "trades" || len(v.Keys) != 2 || v.Scope.Side != "short" || v.Scope.OptionType != "put" {
		t.Fatal(v)
	}
	if v := ask("近半年 QQQ Long Call 亏损Top2"); len(v.Charts) != 0 || v.Action != "" || !strings.Contains(v.Text, "Long") {
		t.Fatal(v)
	}
	if v := ask("近半年 $LONG 亏损Top2"); v.Scope.Asset != "LONG" || v.Scope.Side != "" {
		t.Fatal(v)
	}
	if v := ask("最近 3 笔 Short Put 交易"); len(v.Charts) != 3 || v.ResultKind != "recent_trades" {
		t.Fatal(v)
	}
}

func TestAgentRejectedOptionFilters(t *testing.T) {
	s := optionFixture(t)
	for _, q := range []string{"Short Long", "Call Put", "看空", "看多", "排除 Short", "Short Put 持仓超过7天", "开仓 Delta 小于0.2", "0DTE", "Long 亏损超过500美元", "Long 5张以上", "Short 收益率超过10%"} {
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Today: "2026-12-22", Question: "近一年 " + q + " 亏损Top10"})
		if err == nil || err.Error() == "需要授权" || len(out.Charts) != 0 || out.Action != "" {
			t.Fatal(q, out, err)
		}
	}
}

func TestAgentOptionModel(t *testing.T) {
	s := optionFixture(t)
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	for _, args := range []string{`{"sort":"largest_loss","asset":"SPY"}`, `{"sort":"largest_loss","asset":"SPY","option_type":"put","side":"short"}`, `{"sort":"largest_loss","side":"long"}`, `{"sort":"largest_loss","option_type":"stock"}`, `{"sort":"largest_loss","delta":0.2}`} {
		round := 0
		deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			round++
			data := deepSeekTestEvents(`{"choices":[{"delta":{"content":"已查询"},"finish_reason":"stop"}]}`)
			if round == 1 {
				body, _ := io.ReadAll(r.Body)
				if !strings.Contains(string(body), `"option_type":`) || !strings.Contains(string(body), `"side":`) {
					t.Fatal("missing option schema")
				}
				data = deepSeekTestEvents(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t1","type":"function","function":{"name":"search_trades","arguments":%q}}]},"finish_reason":"tool_calls"}]}`, args))
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(data))}, nil
		})}
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Question: "请解释近一年 SPY Short Put 亏损 Top2", Today: "2026-12-22", Consent: true})
		if !strings.Contains(args, "SPY") {
			if err == nil || round != 1 {
				t.Fatal(args, err)
			}
		} else if err != nil || out.Matched != 2 || out.Scope.Side != "short" || out.Scope.OptionType != "put" {
			t.Fatal(args, out, err)
		}
	}
}

func TestAgentRankingWithoutCount(t *testing.T) {
	s := optionFixture(t)
	if _, err := s.db.Exec("UPDATE trades SET exit=15 WHERE side='long'"); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		q, sort      string
		limit, cards int
	}{
		{"近三个月 Long Call 盈利排名", "largest_gain", 12, 1},
		{"近三个月 Short Put 亏损排行", "largest_loss", 12, 3},
		{"近三个月 Short Put 亏损排名前1笔", "largest_loss", 1, 1},
	} {
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Today: "2026-12-22", Question: tc.q})
		if err != nil || out.ResultKind != "trade_ranking" || out.Sort != tc.sort || out.Requested != tc.limit || len(out.Charts) != tc.cards || out.From != "2026-09-22" || out.Action != "" {
			t.Fatalf("%s: %+v %v", tc.q, out, err)
		}
	}
}
