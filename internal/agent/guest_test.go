package agent

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestGuestHistoryBounds(t *testing.T) {
	ctx := context.Background()
	var conversation GuestConversation
	s := conversation.Assistant(nil, nil, nil, nil)
	in := Input{Question: "首轮", Answer: "只在本页"}
	first, err := s.Append(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Thread = first.Thread
	for i := 1; i <= 120; i++ {
		in.Question = fmt.Sprint(i)
		if _, err = s.Append(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	state, err := s.State(ctx, in.Thread)
	if err != nil || len(state.Turns) != 100 || state.Turns[0].Question != "21" || len(state.Threads) != 1 {
		t.Fatal("rolling history", err, len(state.Turns))
	}
	last, err := s.History(ctx, in.Thread, 3)
	if err != nil || len(last) != 3 || last[0].Question != "118" || last[2].Question != "120" {
		t.Fatal("recent turns", last, err)
	}
	in.Answer = strings.Repeat("x", 32000)
	for i := 0; i < 16; i++ {
		if _, err = s.Append(ctx, in); err != nil {
			t.Fatal(err)
		}
	}
	if conversation.bytes > 256<<10 || len(conversation.turns) > 8 {
		t.Fatal("guest history size bound")
	}
	for i := 0; i < 20; i++ {
		if err = s.ChangeMemory(ctx, Input{Op: "save", Kind: "经验", Body: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if err = s.ChangeMemory(ctx, Input{Op: "save", Kind: "经验", Body: "extra"}); !errors.Is(err, ErrGuestMemories) {
		t.Fatal("temporary memory bound", err)
	}
	state, err = s.State(ctx, in.Thread)
	if err != nil || len(state.Memories) != 20 || state.Memories[0].Body != "19" {
		t.Fatal("memory ordering")
	}
	if err = s.ChangeMemory(ctx, Input{Op: "save", Kind: "偏好", ID: state.Memories[15].ID, Body: "默认查询今年交易"}); err != nil {
		t.Fatal(err)
	}
	state, err = s.State(ctx, 0)
	if err != nil || len(state.Memories) != 20 || !strings.Contains(state.Memories[0].Usage, "工具偏好") || len(state.Turns) != 0 {
		t.Fatal("memory update")
	}
}
