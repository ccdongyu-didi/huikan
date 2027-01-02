package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"huikan/internal/agent"
)

func TestWorkspaceQueries(t *testing.T) { checkWorkspaceQueries(t, positionFixture(t)) }

func TestMySQLWorkspaceQueries(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("queries")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkWorkspaceQueries(t, &service{db: db})
}

func checkWorkspaceQueries(t *testing.T, s *service) {
	t.Helper()
	seedAgent(t, s)
	seedPositions(t, s)
	for _, stmt := range []string{
		"UPDATE trades SET ibkr_close_id='lots',entry=4,fee_rebate=1 WHERE id IN ('demo-01','demo-02')",
		"UPDATE trades SET ibkr_close_id='zero',ibkr_realized=0 WHERE id='demo-03'",
		"INSERT INTO ibkr_close_accounts(close_id,account) VALUES ('lots','A'),('zero','A')",
		"INSERT INTO ibkr_daily_nav VALUES ('A','2025-12-01','USD',100,'test'),('A','2025-12-02','USD',75,'test'),('C','2025-12-02','USD',50,'test')",
		"INSERT INTO ibkr_cash_flow_periods VALUES ('A','USD','2025-12-01','2025-12-02')",
	} {
		if _, err := s.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	get := func(path string, v any) {
		w := serveAPI(t, s, "GET", path, "")
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), v) != nil {
			t.Fatal(path, w.Body.String())
		}
	}
	var list []ratedTrade
	get("/api/trades?from=2026-11-01&to=2026-11-01&asset=spy&account=A&side=long&optionType=call", &list)
	if len(list) != 3 || list[0].NetPnL == nil || *list[0].NetPnL != 0 || list[0].IBKRRealized == nil || *list[0].IBKRRealized != 0 || list[1].Fees != 0 || list[2].Fees != 0 {
		t.Fatal(list)
	}
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	t.Setenv("DEEPSEEK_API_KEY", "test")
	deepSeekClient = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected external call"); return nil, nil })}
	ask := func(account, q string) agent.Reply {
		out, err := s.assistant(1).Ask(context.Background(), agent.Input{Question: q, Today: "2026-12-22", Account: account, Currency: "USD", Consent: true})
		if err != nil || out.Action != "" {
			t.Fatal(q, out, err)
		}
		return out
	}
	out := ask("A", "2026-11-01 SPY Long Call 亏损 Top10")
	if len(out.Charts) != 1 || out.Charts[0].Key != "close:lots" || out.Charts[0].PnL != -400 || out.Charts[0].Quantity != 2 {
		t.Fatal(out)
	}
	if list[1].ClosingKey != out.Charts[0].Key || list[2].ClosingKey != out.Charts[0].Key || list[1].NetPnL == nil || list[2].NetPnL == nil || *list[1].NetPnL+*list[2].NetPnL != out.Charts[0].PnL {
		t.Fatal(list, out)
	}
	var p positionReport
	get("/api/positions?account=A", &p)
	var r riskReport
	get("/api/risk?account=A&currency=USD", &r)
	if r.Drawdown == nil || *r.Drawdown != 25 || p.Date != r.SnapshotDate || p.Target != r.TargetDate || len(p.Rows) != 2 {
		t.Fatal(p, r)
	}
	for _, member := range []bool{false, true} {
		s.member = member
		for _, tc := range []struct {
			account, q string
			want       []string
		}{
			{"A", "当前持仓", []string{p.Target, p.Date, "QQQ", "0.00 USD（券商）", "260.00 USD"}},
			{"B", "查看当前持仓", []string{"报表日空仓"}},
			{"C", "日终持仓", []string{"缺少持仓快照"}},
			{"A", "风险概览", []string{p.Target, p.Date, "25.00 USD", "2025-12-02", "持仓缺口", "净值缺口"}},
		} {
			a := ask(tc.account, tc.q)
			for _, v := range tc.want {
				if a.Account != tc.account || !strings.Contains(a.Text, v) {
					t.Fatal(tc.q, a, v)
				}
			}
		}
		for _, q := range []string{"当前持仓", "风险概览"} {
			if _, err := s.assistant(1).Ask(context.Background(), agent.Input{Question: q, Today: "2026-12-22", Account: "unknown", Consent: true}); err == nil {
				t.Fatal(q)
			}
		}
	}
	for _, path := range []string{"/api/risk?account=A&currency=EUR", "/api/risk?account=unknown", "/api/positions?account=unknown"} {
		if w := serveAPI(t, s, "GET", path, ""); w.Code != 403 {
			t.Fatal(path, w.Code)
		}
	}
}
