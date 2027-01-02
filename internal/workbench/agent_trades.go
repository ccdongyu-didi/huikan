package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"huikan/internal/agent"
	"huikan/internal/ledger"
	"huikan/internal/tradeapp"
)

func (s *service) analysisTrades(ctx context.Context, r agent.Scope, original bool) ([]agent.Transaction, error) {
	b, err := s.readBook(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := []agent.Transaction{}
	for _, u := range analysisSelection(b, r, original) {
		if original {
			// A legacy card has no saved revision. A reused ID cannot be verified.
			reused := false
			for _, t := range u.Members[0].Lots {
				if b.Facts[t.ID].Version > 1 {
					reused = true
				}
			}
			if reused {
				continue
			}
		}
		t := agent.Transaction{Key: u.Key, Stamp: tradeStamp(b, u), Partial: u.Partial, Unknown: u.Net == nil, Mixed: u.Contracts != 1, Assets: u.Assets,
			Closing: ledger.Closing{Asset: u.Asset, Date: u.Date, Side: u.Side, OptionType: u.OptionType, Expiration: u.Expiration, Quantity: u.Quantity, EntryPremium: u.Entry, ExitPremium: u.Exit}}
		if u.Net != nil {
			t.NetPnL = *u.Net
		}
		if u.Strike != nil {
			t.Strike = *u.Strike
		}
		if u.HoldingDays != nil {
			n := float64(*u.HoldingDays)
			t.HoldingDays = &n
		}
		for _, c := range u.Members {
			for _, lot := range c.Lots {
				t.Lots = append(t.Lots, lot.ClosingLot().WithDates())
			}
		}
		if u.OpenDate != "" && !t.Mixed && t.Lots[0].OpenDTE != nil {
			n := float64(*t.Lots[0].OpenDTE)
			t.OpenDTE = &n
		}
		values := func(dim string) map[string]float64 {
			m := map[string]float64{}
			for _, v := range tradeapp.Contributions([]*tradeapp.Transaction{u}, dim) {
				if v.PnL != nil {
					m[v.Label] = *v.PnL
				}
			}
			return m
		}
		t.ByAsset, t.BySide = values("asset"), values("side")
		out = append(out, t)
	}
	return out, nil
}

func analysisSelection(b *tradeSnapshot, r agent.Scope, original bool) []*tradeapp.Transaction {
	f := tradeapp.Filter{From: r.From, To: r.To, Account: r.Account, Asset: r.Asset, Side: r.Side, OptionType: r.OptionType, Result: r.Result, OptionsOnly: true}
	if len(r.ClosingRefs) > 0 {
		f.Refs = map[string]bool{}
		for _, ref := range r.ClosingRefs {
			f.Refs[ref] = true
		}
	}
	if f.Result == "all" {
		f.Result = ""
	}
	selectRows := b.Select
	if original {
		selectRows = b.Originals
	}
	rows := selectRows(f)
	if r.Search == "" {
		return rows
	}
	filtered := rows[:0]
	for _, u := range rows {
		if strings.Contains(strings.ToUpper(u.Asset), strings.ToUpper(r.Search)) {
			filtered = append(filtered, u)
		}
	}
	return filtered
}

// Review text, ratings and group edits which leave membership intact do not
// change analytical identity. Include both full ownership and matched lots.
func tradeStamp(b *tradeSnapshot, u *tradeapp.Transaction) string {
	h := sha256.New()
	e := json.NewEncoder(h)
	e.Encode(u.Key)
	e.Encode(u.ClosingRefs)
	refs := u.ClosingRefs
	if u.Kind == "group" {
		refs = b.Membership(refs[0])
	}
	for _, ref := range refs {
		e.Encode(ref)
		for _, id := range b.Closings[ref].LotIDs {
			fact := b.Facts[id]
			e.Encode(b.rows[id].WorkspaceKey)
			fact.Note, fact.Rating = "", ""
			e.Encode(fact)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
