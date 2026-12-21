package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentIsolation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trades.db")
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	s := service{db: db}
	call := func(owner int64, payload string, status int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "/api/agent", strings.NewReader(payload))
		w := httptest.NewRecorder()
		s.handleAPI(w, r.WithContext(context.WithValue(r.Context(), researchOwner{}, owner)))
		if w.Code != status {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	origin, _ := parseOrigin("https://test.invalid")
	auth := authServer{origin: origin, next: http.HandlerFunc(s.handleAPI)}
	w := httptest.NewRecorder()
	auth.ServeHTTP(w, httptest.NewRequest("POST", "https://test.invalid/api/agent", nil))
	if w.Code != 403 {
		t.Fatal("origin")
	}
	call(0, "{}", 403)
	call(1, `{"op":"save","kind":"理念","body":"超卖抄底"}`, 200)
	call(1, `{"op":"append","question":"test","answer":"ok"}`, 200)
	db.Close()
	s.db, err = openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.db.Close()
	if !strings.Contains(call(1, `{"op":"state","thread":1}`, 200), "超卖抄底") {
		t.Fatal("persistence")
	}
	call(2, `{"op":"state","thread":1}`, 404)
	call(2, `{"op":"delete","id":1}`, 404)
	if strings.Contains(call(2, `{"op":"state"}`, 200), "超卖抄底") {
		t.Fatal("leak")
	}
	call(1, `{"op":"save","id":1,"kind":"规则","body":"VIX ≥ 30"}`, 200)
	if strings.Contains(call(1, `{"op":"state"}`, 200), "超卖抄底") {
		t.Fatal("edit")
	}
	call(1, `{"op":"delete","id":1}`, 200)
	if strings.Contains(call(1, `{"op":"state"}`, 200), "VIX") {
		t.Fatal("delete")
	}
}
func seedAgent(t *testing.T, s *service) {
	for i := 0; i < 14; i++ {
		item := trade{ID: fmt.Sprintf("demo-%02d", i), Asset: "SPY", Market: "美股期权", OptionType: "call", Side: "long", Date: "2026-11-01", OpenDate: "2026-10-30", Expiration: "2026-12-31", Strike: 500, Entry: 1, Exit: 2, Quantity: 1, Multiplier: 100, Fees: 1}
		if i == 0 {
			item.Date = "2025-10-31"
			item.Entry = 8
			item.OpenDate = "2025-10-30"
		}
		if _, err := insertTrade(context.Background(), s.db, item); err != nil {
			t.Fatal(err)
		}
	}
}
func TestAgentRange(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := service{db: db}
	seedAgent(t, &s)
	in := agentInput{Today: "2027-01-31", Question: "查看近三个月交易表现"}
	ask := func() agentReply {
		t.Helper()
		out, err := s.askAgent(context.Background(), 1, in)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	a := ask()
	if len(a.Keys) != 13 || len(a.Samples) != 12 || a.PnL != 1287 || a.From != "2026-10-31" {
		t.Fatal(a)
	}
	in.Today = "2024-05-31"
	a = ask()
	if a.From != "2024-02-29" || len(a.Keys) != 0 {
		t.Fatal(a)
	}
	in.Today = "2026-12-21"
	in.Question = "近三个月交易是否符合我的理念"
	if !strings.Contains(ask().Text, "判据") {
		t.Fatal("criterion")
	}
	if _, err = db.Exec("INSERT INTO agent_memories(owner,kind,body,source) VALUES(1,'规则','VIX ≥ 30','确认')"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ask().Text, "无法判断 13") {
		t.Fatal("missing quotes")
	}
	if _, err = db.Exec("INSERT INTO leaps_daily(date,vix) VALUES('2026-10-30',30)"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(ask().Text, "达到 13") {
		t.Fatal("evidence")
	}
}

func TestAgentCapabilities(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "agent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := service{db: db}
	t.Setenv("HUIKAN_RESEARCH", "0")
	for _, name := range []string{"overview", "trades", "calendar", "risk", "review", "pmcc", "leaps", "market", "spy"} {
		if !strings.Contains(string(indexHTML), `data-view="`+name+`"`) || !strings.Contains(s.agentGuide(), name+" ") {
			t.Fatal(name)
		}
	}
	if !strings.Contains(s.agentGuide(), "未启用") {
		t.Fatal("feature flag")
	}
	t.Setenv("HUIKAN_RESEARCH", "1")
	if strings.Contains(s.agentGuide(), "可手动打开") != strings.Contains(string(indexHTML), `data-view="research"`) {
		t.Fatal("research disabled")
	}
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	calls := 0
	deepSeekClient = &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		body, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(body), "当前页面") || !strings.Contains(string(body), "超卖抄底") {
			t.Error("missing context")
		}
		action := "delete"
		if calls == 2 {
			action = "overview"
		}
		payload := deepSeekTestEvents(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"workbench","arguments":"{\"action\":\"%s\"}"}}]},"finish_reason":"tool_calls"}]}`, action))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	in := agentInput{Question: "看一下首页", Page: []byte(`{"title":"当前页面"}`)}
	plan := func() (agentPlan, error) {
		p, _, e := s.agentPlanFor(context.Background(), in, "超卖抄底")
		return p, e
	}
	if _, e := plan(); e == nil || calls != 0 {
		t.Fatal("consent")
	}
	in.Consent = true
	if _, e := plan(); e == nil {
		t.Fatal("unregistered action")
	}
	if p, e := plan(); e != nil || p.Action != "overview" {
		t.Fatal(p, e)
	}
}

func TestAgentComposition(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := service{db: db}
	seedAgent(t, &s)
	ctx := context.Background()
	in := agentInput{Today: "2026-12-21"}
	ask := func(q string) agentReply {
		t.Helper()
		in.Question = q
		out, e := s.askAgent(ctx, 1, in)
		if e != nil {
			t.Fatal(e)
		}
		in.Scope = out.Scope
		return out
	}
	a := ask("找到亏损最大的交易，并在K线图上展示买入和平仓点")
	if a.Action != "chart" || a.Keys[0] != "trade:demo-00" || a.PnL != -601 {
		t.Fatal(a)
	}
	if ask("找到盈利最大的交易").PnL != 99 {
		t.Fatal("gain")
	}
	if ask("近三个月亏损最大的交易").Action != "" {
		t.Fatal("wrong sign")
	}
	if _, e := db.Exec("UPDATE trades SET asset='TSLA',entry=10 WHERE id='demo-01'"); e != nil {
		t.Fatal(e)
	}
	a = ask("最近三个月哪个标的亏损最多？")
	if a.Scope.Asset != "TSLA" || a.Scope.From != "2026-09-21" {
		t.Fatal(a)
	}
	a = ask("把这个标的的交易全部展示出来")
	if len(a.Keys) != 1 || a.Keys[0] != "trade:demo-01" {
		t.Fatal(a)
	}
	a = ask("把其中亏损最大的一笔放到 K 线上")
	if a.Action != "chart" || a.PnL != -801 {
		t.Fatal(a)
	}
	in.Scope = nil
	in.Consent = true
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	mode := "normal"
	calls := 0
	deepSeekClient = &http.Client{Transport: reviewTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		var payload struct{ Messages []reviewMessage }
		if e := json.NewDecoder(r.Body).Decode(&payload); e != nil {
			t.Fatal(e)
		}
		last := payload.Messages[len(payload.Messages)-1]
		name, args := "search_trades", `{"sort":"largest_loss"}`
		if last.Role == "tool" && mode != "limit" {
			var result struct{ Results []reviewClosing }
			if e := json.Unmarshal([]byte(last.Content), &result); e != nil || len(result.Results) == 0 {
				t.Fatal(last)
			}
			ref := result.Results[0].Ref
			if mode == "invalid" {
				ref = "unknown"
			}
			name = "workbench"
			args = fmt.Sprintf(`{"action":"chart","ref":%q}`, ref)
			if mode == "multi" {
				args = fmt.Sprintf(`{"action":"chart","display_mode":"fit","refs":[%q,%q]}`, ref, result.Results[1].Ref)
			}
		}
		payloadText := deepSeekTestEvents(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"t%d","type":"function","function":{"name":%q,"arguments":%q}}]},"finish_reason":"tool_calls"}]}`, calls, name, args))
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payloadText))}, nil
	})}
	a = ask("画出表现最差的那一笔")
	if calls != 2 || a.Action != "chart" || a.Keys[0] != "trade:demo-01" {
		t.Fatal(a, calls)
	}
	if _, err := db.Exec("INSERT INTO agent_memories(owner,kind,body,source) VALUES(1,'理念','K线图打开时默认使用逐日明细','确认')"); err != nil {
		t.Fatal(err)
	}
	mode = "multi"
	a = ask("把最差的两笔都画出来")
	if a.Mode != "detail" || !strings.Contains(a.Trace, "DeepSeek") || !strings.Contains(a.Trace, "长期偏好") || len(a.Charts) != 2 || a.Charts[0].PnL != -801 || a.Charts[1].PnL != -601 {
		t.Fatal(a)
	}
	if v := ask("这次用全景画出最差的两笔"); v.Mode != "fit" || !strings.Contains(v.Trace, "本次要求") {
		t.Fatal(v)
	}
	mode = "invalid"
	if _, e := s.askAgent(ctx, 1, in); e == nil {
		t.Fatal("accepted fabricated ref")
	}
	mode = "limit"
	calls = 0
	if _, e := s.askAgent(ctx, 1, in); e == nil || calls != 5 {
		t.Fatal("missing limit", calls)
	}
}

func TestAgentYearRanking(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "ranking.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := service{db: db}
	seedAgent(t, &s)
	if _, err = db.Exec("UPDATE trades SET exit=1; UPDATE trades SET exit=99 WHERE id='demo-00'; UPDATE trades SET exit=5,trade_date='2026-01-01' WHERE id='demo-01'; UPDATE trades SET exit=3,trade_date='2026-12-21' WHERE id='demo-02'; UPDATE trades SET exit=50,trade_date='2026-12-22' WHERE id='demo-03'"); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"找出今年盈利的Top3交易，并展示买卖点", "今年盈利 TOP 3 交易看 K 线", "今年盈利前三笔交易的买卖点"} {
		out, e := s.askAgent(context.Background(), 1, agentInput{Question: q, Today: "2026-12-21", Page: []byte(`{"from":"2026-10-01","to":"2026-11-01"}`)})
		if e != nil || out.Action != "chart" || len(out.Charts) != 2 || out.Charts[0].PnL != 399 || out.Charts[1].PnL != 199 || !strings.Contains(out.Text, "只有 2 笔") {
			t.Fatal(q, out, e)
		}
	}
}
