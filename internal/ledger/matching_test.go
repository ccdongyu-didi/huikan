package ledger

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestMatchingIsolationAndFingerprint(t *testing.T) {
	base := Trade{Asset: "XYZ", Side: "long", OptionType: "call", Date: "2026-01-02", Expiration: "2026-02-20", Strike: 100, Quantity: 1, Multiplier: 100}
	fill := func(account, id, position, price string) Execution {
		return Execution{Account: account, Contract: "123", ID: id, Position: position, Price: price, Trade: base, FeePerContract: -.25}
	}
	closeA := fill("A", "10", "C", "4")
	closeA.Trade.Quantity = 2
	closeB := fill("B", "11", "C", "3")
	closeB.Realized = "0"
	matches, open, pending, err := MatchFIFO([]Execution{closeA, fill("A", "2", "O", "2"), closeB, fill("A", "1", "O", "1")}, time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC))
	if err != nil || open != 0 || len(pending) != 0 || len(matches) != 3 {
		t.Fatal(matches, open, pending, err)
	}
	if matches[0].Entry != 1 || matches[1].Entry != 2 || matches[0].Fees != -.5 || matches[0].CloseID != matches[1].CloseID {
		t.Fatal(matches)
	}
	if p := matches[2].IBKRRealized; p == nil || *p != 0 || matches[2].Account != "B" {
		t.Fatal(matches[2])
	}
	// The previous embedded trade had private account and close identifiers.
	got, err := json.Marshal(matches[:2])
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal([]Trade{matches[0].Trade, matches[1].Trade})
	if err != nil || !bytes.Equal(got, want) {
		t.Fatal("fingerprint payload changed", err)
	}
}

func TestClosingAggregation(t *testing.T) {
	lots := []Lot{
		{ID: "1", CloseID: "x", Side: "short", Entry: 3, Exit: 2, Quantity: 2, Multiplier: 100, Fees: -1},
		{ID: "2", CloseID: "x", Side: "short", Entry: 1, Exit: 2, Quantity: 1, Multiplier: 100, Fees: 1},
		{ID: "x", Side: "long", Exit: 2, Quantity: 1, Multiplier: 100},
	}
	lots[0].CalculatePnL(nil)
	lots[1].CalculatePnL(nil)
	zero := 0.
	lots[2].CalculatePnL(&zero)
	groups, refs := GroupClosings(lots)
	if len(groups) != 2 || len(refs) != 2 || groups[0].NetPnL != 100 || groups[0].Quantity != 3 || groups[1].NetPnL != 0 || groups[1].EntryPremium != nil {
		t.Fatal(groups, refs)
	}
}
