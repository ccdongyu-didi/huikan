package workbench

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"huikan/internal/agent"
	"huikan/internal/model"
)

func TestAgentBoundaries(t *testing.T) {
	checkAgentBoundaries(t, positionFixture(t).db, "SELECT RAISE(ABORT,'scope failure')")
}

func TestMySQLAgentBoundaries(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("assistant")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkAgentBoundaries(t, db, "SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT='scope failure'")
}

type recordingPlanner struct {
	rounds   int
	messages []model.Message
}

func (m *recordingPlanner) Round(_ context.Context, messages []model.Message, _ []any) (model.Message, error) {
	m.rounds++
	m.messages = messages
	return model.Message{Role: "assistant", Content: "仅供测试"}, nil
}

func checkAgentBoundaries(t *testing.T, db *sql.DB, failure string) {
	t.Helper()
	ctx := context.Background()
	m := &recordingPlanner{}
	owner := agent.New(db, 1, agent.Options{Model: m})
	other := agent.New(db, 2, agent.Options{Model: m})
	local := agent.New(db, 1, agent.Options{LocalOnly: true, Model: m})
	input := agent.Input{Question: "解释交易表现的原因", Today: "2026-12-21"}
	if _, err := owner.Ask(ctx, input); err == nil {
		t.Fatal("missing consent accepted")
	}
	input.Consent = true
	if _, err := local.Ask(ctx, input); err == nil {
		t.Fatal("local service invoked planner")
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := owner.Append(ctx, agent.Input{Question: "旧记录", Answer: "older-than-three", Scope: &agent.Scope{Account: "A"}})
	if err != nil {
		t.Fatal(err)
	}
	input.Thread = saved.Thread
	if _, err := other.Ask(ctx, input); !errors.Is(err, agent.ErrThread) {
		t.Fatal("foreign thread", err)
	}
	if m.rounds != 0 {
		t.Fatal("unauthorized model call")
	}
	if turns, err := other.History(ctx, saved.Thread, 100); err != nil || len(turns) != 0 {
		t.Fatal("foreign history", turns, err)
	}
	input.Answer = "不应提交"
	input.Scope = &agent.Scope{Account: "B", Keys: []string{"trade:1"}, Stamps: []string{"stamp"}}
	input.Charts = []agent.ChartItem{{Key: "trade:1", Stamp: "stamp", Asset: "SPY", Date: "2026-11-01"}}
	if _, err := other.Append(ctx, input); err == nil {
		t.Fatal("foreign append accepted")
	}
	// Fail after the turn and card are written. Both the new-thread and existing-thread
	// paths must roll back, including the scope tied to the prior successful turn.
	exec("CREATE TRIGGER fail_scope BEFORE INSERT ON agent_scopes FOR EACH ROW BEGIN " + failure + "; END")
	for _, thread := range []int64{0, saved.Thread} {
		failed := input
		failed.Thread = thread
		if _, err := owner.Append(ctx, failed); err == nil || !strings.Contains(err.Error(), "scope failure") {
			t.Fatal("expected scope failure", err)
		}
	}
	exec("DROP TRIGGER fail_scope")
	state, err := owner.State(ctx, saved.Thread)
	if err != nil || len(state.Threads) != 1 || len(state.Turns) != 1 {
		t.Fatal(state, err)
	}
	var cards int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM agent_turn_cards").Scan(&cards); err != nil || cards != 0 {
		t.Fatal(cards, err)
	}
	scope, err := owner.SavedScope(ctx, saved.Thread)
	if err != nil || scope == nil || scope.Account != "A" {
		t.Fatal(scope, err)
	}
	for _, turn := range [][2]string{{"第一轮", "allowed-one"}, {"风险概览", "private-risk"}, {"当前持仓", "private-positions"}} {
		if _, err := owner.Append(ctx, agent.Input{Thread: saved.Thread, Question: turn[0], Answer: turn[1]}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := owner.Ask(ctx, input); err != nil {
		t.Fatal(err)
	}
	if m.rounds != 1 || len(m.messages) != 4 || m.messages[2].Content != "allowed-one" {
		t.Fatalf("history selection: %+v", m.messages)
	}
	for _, msg := range m.messages {
		for _, secret := range []string{"older-than-three", "private-risk", "private-positions", "不应提交"} {
			if strings.Contains(msg.Content, secret) {
				t.Fatal("history leak", secret)
			}
		}
	}
}
