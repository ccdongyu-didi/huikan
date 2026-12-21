package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentPreferences(t *testing.T) {
	db, e := openDatabase(filepath.Join(t.TempDir(), "agent.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s := service{db: db}
	seedAgent(t, &s)
	exec := func(query string) {
		t.Helper()
		if _, err := db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO agent_memories(owner,kind,body,source) VALUES
 (1,'理念','K线图打开时默认使用逐日明细','确认'),
 (1,'偏好','默认查询今年的交易','确认'),
 (1,'偏好','默认按净盈亏降序','确认'),
 (1,'理念','超卖抄底','确认')`)
	in := agentInput{Today: "2026-12-21"}
	ask := func(user int64, q string) agentReply {
		t.Helper()
		in.Question = q
		out, e := s.askAgent(context.Background(), user, in)
		if e != nil {
			t.Fatal(e)
		}
		return out
	}
	q := "找出今年盈利的Top3交易，并展示买卖点"
	a := ask(1, q)
	if a.Mode != "detail" || len(a.Charts) != 3 || len(a.Scope.Keys) != 3 || !strings.Contains(a.Trace, "长期偏好") {
		t.Fatal(a)
	}
	if v := ask(1, q+"，这次用全景"); v.Mode != "fit" || !strings.Contains(v.Trace, "本次要求") {
		t.Fatal(v)
	}
	if ask(1, q).Mode != "detail" || ask(2, q).Mode != "fit" {
		t.Fatal("temporary override leaked")
	}
	if v := ask(1, "查看交易记录"); v.Order != "pnl_desc" || v.From != "2026-01-01" || len(v.Keys) != 13 {
		t.Fatal(v)
	}
	if v := ask(1, "查看近三个月交易表现"); v.From != "2026-09-21" {
		t.Fatal(v)
	}
	if v := ask(1, "找出亏损最大的交易"); v.Action != "" {
		t.Fatal(v)
	}
	if v := ask(1, "找出全部历史亏损最大的交易"); v.PnL != -601 {
		t.Fatal(v)
	}
	exec("INSERT INTO agent_memories(owner,kind,body,source) VALUES(1,'偏好','K线默认全景','确认')")
	if ask(1, q).Mode != "fit" {
		t.Fatal("newer setting ignored")
	}
	exec("DELETE FROM agent_memories WHERE id=5")
	if ask(1, q).Mode != "detail" {
		t.Fatal("stale setting")
	}
	exec("UPDATE agent_memories SET body='K线默认全景' WHERE id=1")
	if ask(1, q).Mode != "fit" {
		t.Fatal("edit ignored")
	}
	exec("DELETE FROM agent_memories WHERE id=1")
	if !strings.Contains(ask(1, q).Trace, "系统默认") {
		t.Fatal("deleted setting recalled")
	}
	in.Scope = a.Scope
	b := ask(1, "这些交易符合我的交易理念吗")
	if len(b.Keys) != 3 || !strings.Contains(b.Text, "超卖抄底") {
		t.Fatal(b)
	}
	if v := ask(1, "打开第二笔"); v.Keys[0] != a.Keys[1] || len(v.Scope.Keys) != 3 {
		t.Fatal(v)
	}
	if _, err := db.Exec("DELETE FROM trades WHERE id=?", strings.TrimPrefix(a.Keys[1], "trade:")); err != nil {
		t.Fatal(err)
	}
	in.Question = "打开第二笔"
	if _, err := s.askAgent(context.Background(), 1, in); err == nil {
		t.Fatal("stale object accepted")
	}
	in.Scope = nil
	if _, err := s.askAgent(context.Background(), 1, in); err == nil {
		t.Fatal("prior thread leaked")
	}
}

func TestAgentCognitiveMemory(t *testing.T) {
	for _, body := range []string{"如果盈利，K线默认全景", "K线默认使用逐日明细或者全景", "不要默认打开全景K线", "我主要做超卖抄底"} {
		if memorySetting(agentItem{Kind: "理念", Body: body}).Key != "" {
			t.Fatal(body)
		}
	}
}

func TestAgentRollingYearLossRanking(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "ranking.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := service{db: db}
	seedAgent(t, &s)
	// Eleven in-range losses, one gain and two larger losses outside the period.
	_, err = db.Exec(`UPDATE trades SET entry=3+CAST(substr(id,6) AS INTEGER);
 UPDATE trades SET trade_date='2025-12-21',open_date='2025-12-20',entry=90 WHERE id='demo-00';
 UPDATE trades SET trade_date='2026-12-23',entry=80 WHERE id='demo-01';
 UPDATE trades SET entry=1 WHERE id='demo-02';
 UPDATE trades SET trade_date='2025-12-22',open_date='2025-12-20' WHERE id='demo-13';
 UPDATE trades SET trade_date='2026-12-22' WHERE id='demo-12';
 INSERT INTO agent_memories(owner,kind,body,source) VALUES(1,'偏好','交易默认查看今年','确认')`)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"近一年，已平仓的交易中，亏损Top10", "最近 12 个月已平仓亏损 TOP 10", "过去1年亏损前十笔"} {
		out, err := s.askAgent(context.Background(), 1, agentInput{Question: q, Today: "2026-12-22", Page: []byte(`{"from":"2026-11-01","to":"2026-11-30"}`)})
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		if out.Action != "" || out.ResultKind != "trade_ranking" || out.Scope == nil || out.Scope.From != "2025-12-22" || out.Scope.To != "2026-12-22" || len(out.Charts) != 10 || len(out.Scope.Keys) != 10 || !strings.HasPrefix(out.Trace, "本地") {
			t.Fatalf("%s: %+v", q, out)
		}
		for i, c := range out.Charts {
			if c.PnL != float64(-1401+100*i) || c.Key != out.Scope.Keys[i] {
				t.Fatalf("%s #%d: %+v", q, i+1, c)
			}
		}
	}

	if _, err := db.Exec("UPDATE trades SET exit=entry+1 WHERE id<'demo-12'"); err != nil {
		t.Fatal(err)
	}
	out, err := s.askAgent(context.Background(), 1, agentInput{Question: "近一年，已平仓的交易中，亏损Top10", Today: "2026-12-22"})
	if err != nil || len(out.Charts) != 2 || !strings.Contains(out.Text, "只有 2 笔") {
		t.Fatal(out, err)
	}
}
