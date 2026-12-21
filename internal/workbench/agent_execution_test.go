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
