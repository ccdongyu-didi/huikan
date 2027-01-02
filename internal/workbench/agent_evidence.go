package workbench

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"reflect"
	"sync"
	"time"

	"huikan/internal/agent"
	"huikan/internal/tradeapp"
)

// A random handle refers to one immutable server result. It cannot grant
// workspace access. Saving is single use, re-filtering remains read only.
type tradeReceipt struct {
	owner        string
	until        time.Time
	thread       int64
	question     string
	scope        *agent.Scope
	keys, stamps []string
	charts       []agent.ChartItem
	original     bool
	save         bool
}

var receipts = struct {
	sync.Mutex
	byID map[string]tradeReceipt
}{byID: make(map[string]tradeReceipt)}

func receiptOwner(ctx context.Context) string {
	u, _ := ctx.Value(workspaceIdentity{}).(identity)
	if u.ID == 0 {
		u.ID, _ = ctx.Value(sessionUserKey{}).(int64)
	}
	return u.Scope()
}

func issueReceipt(ctx context.Context, in agent.Input, out *agent.Reply) {
	if out.Scope == nil || len(out.Keys) == 0 && len(out.Scope.Keys) == 0 {
		return
	}
	var nonce [24]byte
	rand.Read(nonce[:])
	out.Proof = base64.RawURLEncoding.EncodeToString(nonce[:])
	now := time.Now()
	proof := tradeReceipt{owner: receiptOwner(ctx), until: now.Add(10 * time.Minute), thread: in.Thread, question: in.Question, scope: out.Scope, keys: out.Keys, stamps: out.Evidence, charts: out.Charts, original: out.Original, save: in.Op == "ask"}
	receipts.Lock()
	defer receipts.Unlock()
	// Bound memory even when clients abandon questions without appending.
	var earliest time.Time
	first := ""
	for id, p := range receipts.byID {
		if !p.until.After(now) {
			delete(receipts.byID, id)
			continue
		}
		if first == "" || p.until.Before(earliest) {
			first, earliest = id, p.until
		}
	}
	if len(receipts.byID) >= 512 {
		delete(receipts.byID, first)
	}
	receipts.byID[out.Proof] = proof
}

func lookupReceipt(ctx context.Context, id string, save *agent.Input) (tradeReceipt, bool) {
	receipts.Lock()
	defer receipts.Unlock()
	p, ok := receipts.byID[id]
	if !ok || !time.Now().Before(p.until) || p.owner != receiptOwner(ctx) {
		return tradeReceipt{}, false
	}
	if save != nil {
		if !p.save || save.Thread != p.thread || save.Question != p.question || !reflect.DeepEqual(save.Charts, p.charts) || !reflect.DeepEqual(save.Scope, p.scope) {
			return tradeReceipt{}, false
		}
		p.save = false
		receipts.byID[id] = p
		save.Scope, save.Charts = p.scope, p.charts
	}
	return p, true
}

func (p tradeReceipt) selectRows(b *tradeSnapshot, f tradeapp.Filter) ([]*tradeapp.Transaction, bool) {
	if p.scope == nil || len(p.keys) != len(p.stamps) {
		return nil, false
	}
	byKey := map[string]*tradeapp.Transaction{}
	for _, u := range analysisSelection(b, *p.scope, p.original) {
		byKey[u.Key] = u
	}
	rows := make([]*tradeapp.Transaction, 0, len(p.keys))
	refs := map[string]bool{}
	for i, k := range p.keys {
		u := byKey[k]
		if u == nil || tradeStamp(b, u) != p.stamps[i] {
			return nil, false
		}
		delete(byKey, k)
		rows = append(rows, u)
		for _, ref := range u.ClosingRefs {
			refs[ref] = true
		}
	}
	// A filter added in the list can only narrow the original evidence.
	if f.From == "" && f.To == "" && f.Account == "" && f.Asset == "" && f.Side == "" && f.Result == "" && f.OptionType == "" {
		return rows, true
	}
	f.Refs = refs
	project := b.Select
	if p.original {
		project = b.Originals
	}
	for _, u := range project(f) {
		byKey[u.Key] = u
	}
	rows = rows[:0]
	for _, k := range p.keys {
		if u := byKey[k]; u != nil {
			rows = append(rows, u)
		}
	}
	return rows, true
}

func (s *service) checkAppend(ctx context.Context, in *agent.Input) error {
	if in.Proof == "" && len(in.Charts) == 0 && (in.Scope == nil || len(in.Scope.Keys) == 0 && len(in.Scope.Stamps) == 0) {
		return nil
	}
	p, ok := lookupReceipt(ctx, in.Proof, in)
	if !ok {
		return agent.ErrCards
	}
	b, err := s.readBook(ctx, nil)
	if err != nil {
		return errors.New("无法确认交易范围")
	}
	if _, ok := p.selectRows(b, tradeapp.Filter{}); !ok {
		return agent.ErrCards
	}
	return nil
}
