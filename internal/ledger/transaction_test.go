package ledger

import "testing"

func TestTransactionMetrics(t *testing.T) {
	a := Trade{ID: "a", Asset: "SPY", IBKRCloseID: "x", Side: "long", OptionType: "call", Strike: 1, Expiration: "2026-04-01", Date: "2026-03-04", OpenDate: "2026-03-01", Multiplier: 100, Quantity: 2, Entry: 1, Exit: 3}
	b := a
	b.ID = "b"
	b.Quantity = 3
	b.Entry = 2
	index := map[string]*ReviewClosing{}
	add := func(x Trade) *ReviewClosing { AppendReviewLot(index, x, "a"); return index[x.ClosingLot().Key()] }
	c := add(a)
	add(b)
	m := TransactionMetrics([]*ReviewClosing{c})
	if *m.Entry != 1.6 || *m.Exit != 3 || *m.Net != 700 || *m.HoldingDays != 3 || *m.OpeningPremium != 800 {
		t.Fatal(m)
	}
	a.IBKRCloseID = "y"
	a.Fees = -1
	a.Quantity = 1
	d := add(a)
	b.IBKRCloseID = "z"
	b.IBKRRealized = new(float64)
	e := add(b)
	m = TransactionMetrics([]*ReviewClosing{d, e})
	if *m.Net != 201 || *m.Fees != -1 || m.MissingFees != 1 || m.Entry != nil || *e.NetPnL != 0 {
		t.Fatal(m)
	}
	a.Strike = 0
	add(a)
	m = TransactionMetrics([]*ReviewClosing{c, d, e})
	if m.Net != nil || *m.Known != 700 || m.Missing != 1 || TransactionMetrics([]*ReviewClosing{d}).Known != nil {
		t.Fatal(m)
	}
}

func TestSplitExitMetrics(t *testing.T) {
	a := Trade{ID: "1", IBKRCloseID: "c1", Asset: "SPY", Side: "long", OptionType: "call", Strike: 510, Expiration: "2026-04-01", Date: "2026-03-04", OpenDate: "2026-03-01", Quantity: 2, Multiplier: 100, Entry: 1, Exit: 3}
	b := a
	b.ID, b.IBKRCloseID, b.OpenDate, b.Entry, b.Quantity = "2", "c2", "2026-03-02", 2, 3
	index := map[string]*ReviewClosing{}
	add := func(x Trade) { AppendReviewLot(index, x, "A") }
	add(a)
	add(b)
	m := TransactionMetrics([]*ReviewClosing{index["close:c1"], index["close:c2"]})
	if m.Quantity != 5 || *m.Entry != 1.60 || *m.Exit != 3 || *m.Net != 700 || m.HoldingDays != nil {
		t.Fatal(m)
	}
	index = map[string]*ReviewClosing{}
	a.Quantity, a.Fees = 1, -1
	b.IBKRCloseID, b.Quantity, b.Entry, b.Fees = "c1", 1, 4, 1
	add(a)
	add(b)
	c := b
	c.ID, c.IBKRCloseID, c.Entry, c.IBKRRealized = "3", "c2", 0, new(float64)
	add(c)
	d := a
	d.ID, d.IBKRCloseID, d.Fees = "4", "c3", 160
	add(d)
	d.ID, d.Strike = "5", 0
	add(d)
	m = TransactionMetrics([]*ReviewClosing{index["close:c1"], index["close:c2"], index["close:c3"]})
	if m.Net != nil || *m.Known != 100 || m.Missing != 1 || m.Entry != nil || *index["close:c2"].NetPnL != 0 || m.MissingFees != 1 {
		t.Fatal(m)
	}
}
