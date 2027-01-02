package agent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
)

// GuestConversation lives for one guest page. The HTTP layer grants exclusive
// access per request. Neither the token nor the conversation touches MySQL.
type GuestConversation struct {
	nextID   int64
	memories []Item
	turns    []guestTurn
	bytes    int
}

type guestTurn struct {
	thread int64
	turn   Turn
	scope  *Scope
	size   int
}

var ErrGuestMemories = errors.New("临时记忆已满，请先删除不用的记忆")

// Guest tools can read the sample workspace. They never see login credentials,
// a persistent conversation store, import tools or a local Python process.
func (g *GuestConversation) Assistant(sample *sql.DB, model Model, slots chan struct{}, trades TradeReader) *Service {
	return newService(sample, g, Options{Transactions: trades, Simulated: true, Model: model, ModelSlots: slots})
}

func (g *GuestConversation) OwnsThread(_ context.Context, id int64) bool {
	return slices.ContainsFunc(g.turns, func(t guestTurn) bool { return t.thread == id })
}

func (g *GuestConversation) SavedScope(ctx context.Context, id int64) (*Scope, error) {
	if !g.OwnsThread(ctx, id) {
		return nil, ErrThread
	}
	for i := len(g.turns) - 1; i >= 0; i-- {
		t := g.turns[i]
		if t.thread == id && t.scope != nil {
			scope := *t.scope
			scope.Keys = slices.Clone(t.scope.Keys)
			return &scope, nil
		}
	}
	return nil, nil
}

func (g *GuestConversation) items(_ context.Context, memory bool) ([]Item, error) {
	out := []Item{}
	if memory {
		return append(out, g.memories...), nil
	}
	seen := map[int64]bool{}
	for _, t := range g.turns {
		if !seen[t.thread] {
			seen[t.thread] = true
			title := []rune(t.turn.Question)
			out = append(out, Item{ID: t.thread, Body: string(title[:min(36, len(title))])})
		}
	}
	slices.Reverse(out)
	return out, nil
}

func (g *GuestConversation) changeMemory(_ context.Context, in Input) error {
	if in.ID != 0 {
		i := slices.IndexFunc(g.memories, func(item Item) bool { return item.ID == in.ID })
		if i < 0 {
			return ErrMissingMemory
		}
		g.memories = slices.Delete(g.memories, i, i+1)
		if in.Op == "delete" {
			return nil
		}
	} else {
		if len(g.memories) >= 20 {
			return ErrGuestMemories
		}
		g.nextID++
		in.ID = g.nextID
	}
	item := Item{ID: in.ID, Kind: in.Kind, Body: in.Body}
	item.Usage = memoryUsage(item)
	g.memories = slices.Insert(g.memories, 0, item)
	return nil
}

func (g *GuestConversation) appendTurn(ctx context.Context, in Input) (SavedTurn, error) {
	if in.Thread != 0 && !g.OwnsThread(ctx, in.Thread) {
		return SavedTurn{}, ErrThread
	}
	if in.Thread == 0 {
		g.nextID++
		in.Thread = g.nextID
	}
	g.nextID++
	turn := Turn{ID: g.nextID, Question: in.Question, Answer: in.Answer, Charts: in.Charts}
	// Bound retained history independently of the number of questions asked.
	const maxBytes = 256 << 10
	raw, err := json.Marshal(struct {
		Turn
		Scope *Scope
	}{turn, in.Scope})
	if err != nil || len(raw) > maxBytes {
		return SavedTurn{}, ErrMessage
	}
	for len(g.turns) >= 100 || g.bytes+len(raw) > maxBytes {
		g.bytes -= g.turns[0].size
		g.turns = slices.Delete(g.turns, 0, 1)
	}
	g.turns = append(g.turns, guestTurn{in.Thread, turn, in.Scope, len(raw)})
	g.bytes += len(raw)
	return SavedTurn{Thread: in.Thread, ID: turn.ID}, nil
}

func (g *GuestConversation) History(_ context.Context, thread int64, limit int) ([]Turn, error) {
	out := []Turn{}
	for i := len(g.turns) - 1; i >= 0 && len(out) < limit; i-- {
		if t := g.turns[i]; t.thread == thread {
			out = append(out, t.turn)
		}
	}
	slices.Reverse(out)
	return out, nil
}

func (g *GuestConversation) savedCards(_ context.Context, thread, id int64) (savedAgentCards, string, error) {
	for _, t := range g.turns {
		if t.thread == thread && t.turn.ID == id && t.scope != nil {
			return savedCardsFor(Input{Scope: t.scope, Charts: t.turn.Charts}), t.turn.Question, nil
		}
	}
	return savedAgentCards{}, "", ErrCards
}
