package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"huikan/internal/agent"
)

func rankingFixture(t *testing.T) *service {
	db, err := openDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &service{db: db}
	seedAgent(t, s)
	if _, err = db.Exec("UPDATE trades SET entry=4 WHERE id!='demo-00'"); err != nil {
		t.Fatal(err)
	}
	return s
}
func TestTradeActions(t *testing.T) {
	s := rankingFixture(t)
	for _, tc := range []struct {
		q, action string
		n         int
	}{
		{"近半年亏损Top10", "", 10}, {"最近12笔已平仓交易", "", 12}, {"亏损最大的交易", "", 1},
		{"去年亏损前三笔", "", 1}, {"上月亏损前十笔", "", 10}, {"近30天亏损Top10", "", 0},
		{"2026-11-01至2026-11-30亏损Top10", "", 10},
		{"近半年亏损Top10并展示买卖点", "chart", 10}, {"在交易记录中筛选近半年亏损Top10", "trades", 10},
	} {
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Question: tc.q, Today: "2026-12-22"})
		if err != nil || out.Action != tc.action || len(out.Charts) != tc.n || out.ResultKind == "" {
			t.Errorf("%s: %+v %v", tc.q, out, err)
		}
	}
	for _, q := range []string{"亏损Top0", "最近13笔", "盈利前十三笔"} {
		if _, err := s.assistant(1).Ask(context.Background(), agent.Input{Question: q, Today: "2026-12-22"}); err == nil || !strings.Contains(err.Error(), "12") {
			t.Fatal(q, err)
		}
	}
}

func TestTradeModelResults(t *testing.T) {
	s := rankingFixture(t)
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	q := "近半年亏损Top10"
	in := agent.Input{Today: "2026-12-22", Question: q}
	local, e := s.assistant(1).Ask(context.Background(), in)
	if e != nil {
		t.Fatal(e)
	}
	const groupNote = "private-review-group-marker"
	d := getReviewDay(t, s, "2026-11-01")
	groupCall(t, s, "PUT", adjustment(d, d.Singles[:2]), 200)
	d = getReviewDay(t, s, d.Date)
	changeGroupNote(t, s, d, d.Groups[0].Group, groupNote, 200)
	again, err := s.assistant(1).Ask(context.Background(), in)
	if err != nil || len(again.Keys) != 10 || again.Keys[0] != "group:"+d.Groups[0].Group.ID || again.Charts[0].PnL != -402 || again.Matched != local.Matched-1 || strings.Contains(reviewJSON(t, again), groupNote) {
		t.Fatal("incorrect group ranking or leaked review text", err, again.Keys)
	}
	local = again
	saved, err := s.assistant(1).Append(context.Background(), agent.Input{Question: "风险概览", Answer: "private-snapshot-marker"})
	if err != nil {
		t.Fatal(err)
	}
	in.Thread = saved.Thread
	in.Question = "请解释" + q
	if _, e = s.assistant(1).Ask(context.Background(), in); e == nil || e.Error() != "需要授权" {
		t.Fatal(e)
	}
	in.Consent = true
	for _, mode := range []string{"text", "group", "ambiguous", "selected", "invalid", "other", "aggregate"} {
		t.Run(mode, func(t *testing.T) {
			round := 0
			deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				round++
				body, err := io.ReadAll(r.Body)
				if err != nil || strings.Contains(string(body), "private-snapshot-marker") || strings.Contains(string(body), groupNote) {
					t.Fatal("local snapshot sent to model", err)
				}
				name, args := "search_trades", `{"sort":"largest_loss","from":"2026-12-01"}`
				if mode == "other" {
					args = `{"sort":"largest_gain"}`
				}
				if mode == "group" && round == 1 {
					name = "group_trades"
				}
				content := deepSeekTestEvents(`{"choices":[{"delta":{"content":"已查询"},"finish_reason":"stop"}]}`)
				if round == 1 || round == 2 && slices.Contains([]string{"group", "ambiguous", "selected", "invalid"}, mode) || round == 3 && (mode == "selected" || mode == "invalid") {
					if round == 3 {
						name = "workbench"
						id := "result-2"
						if mode == "invalid" {
							id = "result-42"
						}
						args = fmt.Sprintf(`{"action":"results","result_id":%q}`, id)
					}
					content = deepSeekTestEvents(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, round, name, args))
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(content))}, nil
			})}
			input := in
			if mode == "aggregate" {
				input.Question = "请分析近半年胜率"
			}
			got, err := s.assistant(1).Ask(context.Background(), input)
			if mode == "ambiguous" || mode == "invalid" || mode == "other" {
				if err == nil {
					t.Fatal("expected clarification")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "aggregate" {
				if len(got.Charts) > 0 {
					t.Fatal(got)
				}
				return
			}
			a, _ := json.Marshal(got.Charts)
			b, _ := json.Marshal(local.Charts)
			if string(a) != string(b) || got.Action != "" || got.Scope.From != local.Scope.From || !slices.Equal(got.Keys, local.Keys) {
				t.Fatal(got)
			}
			follow, err := s.assistant(1).Ask(context.Background(), agent.Input{Today: in.Today, Question: "打开第十笔", Scope: got.Scope})
			if err != nil || len(follow.Keys) != 1 || follow.Keys[0] != local.Keys[9] {
				t.Fatal(follow, err)
			}
		})
	}
}

func TestTradeRankingLotsAndScope(t *testing.T) {
	s := rankingFixture(t)
	if _, err := s.db.Exec("UPDATE trades SET ibkr_close_id='lots' WHERE id IN ('demo-01','demo-02')"); err != nil {
		t.Fatal(err)
	}
	in := agent.Input{Today: "2026-12-22", Question: "2026 年第四季度亏损 Top 12"}
	out, err := s.assistant(1).Ask(context.Background(), in)
	if err != nil || len(out.Charts) != 12 || out.Charts[0].Key != "close:lots" || out.Charts[0].PnL != -402 || out.Charts[0].Quantity != 2 {
		t.Fatal(out, err)
	}
	in.Account = "another-account"
	if out, err = s.assistant(1).Ask(context.Background(), in); err != nil || len(out.Charts) != 0 || out.Action != "" {
		t.Fatal(out, err)
	}
	in.Page = []byte(`{"batch":true}`)
	if _, err = s.assistant(1).Ask(context.Background(), in); err == nil {
		t.Fatal("ignored batch")
	}
}
