package workbench

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/agent"
)

func TestAgentTurnCards(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "cards.db")
	db, e := openDatabase(path)
	if e != nil {
		t.Fatal(e)
	}
	s := service{db: db}
	seedAgent(t, &s)
	old, e := s.assistant(1).Append(ctx, agent.Input{Question: "旧消息", Answer: "历史文字"})
	if e != nil {
		t.Fatal(e)
	}
	q := "今年盈利 Top3 交易，展示买卖点"
	save := func(question string) agent.SavedTurn {
		t.Helper()
		in := agent.Input{Thread: old.Thread, Today: "2026-12-21", Question: question}
		reply, e := s.assistant(1).Ask(ctx, in)
		if e != nil {
			t.Fatal(e)
		}
		in.Scope, in.Charts, in.Answer = reply.Scope, reply.Charts, reply.Text
		if !agent.ValidCards(in) || len(in.Charts) != 3 {
			t.Fatal(in)
		}
		saved, e := s.assistant(1).Append(ctx, in)
		if e != nil {
			t.Fatal(e)
		}
		return saved
	}
	first := save(q)
	second := save(q + "，这次用全景")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	s.db, e = openDatabase(path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.db.Close()
	turns, e := s.assistant(1).History(ctx, old.Thread, 100)
	if e != nil || len(turns) != 3 || turns[0].Answer != "历史文字" || len(turns[0].Charts) != 0 || len(turns[1].Charts) != 3 || turns[1].ID != first.ID {
		t.Fatal(turns, e)
	}
	if _, e = s.db.Exec("INSERT INTO agent_memories(owner,kind,body,source) VALUES(1,'偏好','K线图打开时默认使用逐日明细','确认')"); e != nil {
		t.Fatal(e)
	}
	in := agent.Input{Thread: first.Thread, ID: first.ID, Target: "chart", Position: 2}
	a, e := s.assistant(1).OpenCard(ctx, in)
	if e != nil || a.Mode != "detail" || a.Keys[0] != turns[1].Charts[1].Key {
		t.Fatal(a, e)
	}
	if _, e = s.assistant(2).OpenCard(ctx, in); e == nil {
		t.Fatal("cross-owner access")
	}
	in.ID = second.ID
	if a, e = s.assistant(1).OpenCard(ctx, in); e != nil || a.Mode != "detail" {
		t.Fatal(a, e)
	}
	in.Target = "locate"
	if a, e = s.assistant(1).OpenCard(ctx, in); e != nil || a.Action != "locate" {
		t.Fatal(a, e)
	}
	in.Position = 4
	if _, e = s.assistant(1).OpenCard(ctx, in); e == nil {
		t.Fatal("out-of-range position")
	}
	in.Position = 2
	in.Thread++
	if _, e = s.assistant(1).OpenCard(ctx, in); e == nil {
		t.Fatal("cross-thread access")
	}
	in.Thread--
	for _, stmt := range []string{"UPDATE trades SET strike=strike+1 WHERE id=?", "DELETE FROM trades WHERE id=?"} {
		if _, e = s.db.Exec(stmt, strings.TrimPrefix(turns[1].Charts[1].Key, "trade:")); e != nil {
			t.Fatal(e)
		}
		if _, e = s.assistant(1).OpenCard(ctx, in); e == nil {
			t.Fatal("stale trade accepted")
		}
	}
	in.Position = 1
	if _, e = s.assistant(1).OpenCard(ctx, in); e != nil {
		t.Fatal(e)
	}
}
