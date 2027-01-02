package ledger

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func sampleChain(t *testing.T, short bool, qty ...int) ChainInput {
	t.Helper()
	days := []string{"02", "06", "18", "30", "30"}
	prices := []string{"28", "21", "30", "35", "37"}
	arc := ChainArchive{Contract: "xyz", From: "2026-03-01", To: "2026-03-31"}
	for i, q := range qty {
		date := "2026-03-" + days[i]
		at, _ := time.Parse(time.DateOnly, date)
		tr := Trade{Asset: "SPY", OptionType: "call", Side: "long", Date: date, Expiration: "2026-12-18", Strike: 550, Multiplier: 100, Quantity: math.Abs(float64(q))}
		f := Execution{ID: fmt.Sprint(i), Account: "A", Contract: arc.Contract, At: at.Add(time.Duration(i) * time.Hour), Action: "BUY", Position: "O", Price: prices[i], FeePerContract: 6}
		if short {
			tr.Side = "short"
			tr.OptionType = "put"
		}
		if q < 0 {
			f.Position = "C"
		}
		if (q < 0) != short {
			f.Action = "SELL"
		}
		f.Trade = tr
		arc.Fills = append(arc.Fills, f)
	}
	rows, _, _, err := MatchFIFO(arc.Fills, time.Date(2026, 4, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	in := ChainInput{Target: arc.To, Archive: arc, Snapshots: []ChainSnapshot{{"2026-02-28", 0}}}
	for _, r := range rows {
		r.Trade.IBKRCloseID = r.CloseID
		in.Lots = append(in.Lots, ChainLot{Trade: r.Trade, Account: r.Account})
	}
	in.Anchor = in.Lots[0]
	return in
}

func TestChainLinked(t *testing.T) {
	in := sampleChain(t, false, 3, 2, -2, -3)
	in.Archive = ChainArchive{}
	extra := in.Anchor
	extra.Account = "B"
	extra.ID = "other"
	in.Lots = append(in.Lots, extra)
	for _, l := range in.Lots[:3] {
		in.Anchor = l
		for _, in.Open = range []bool{true, false} {
			c := BuildChain(in)
			if len(c.Events) != 4 || c.Status != "partial" || c.Events[0].Matched != 3 || c.Summary.Remaining != nil || *c.Summary.Net != 3840 {
				t.Fatal(c)
			}
		}
	}
	for i := range in.Lots {
		in.Lots[i].IBKROpenID = ""
	}
	in.Anchor = in.Lots[0]
	if c := BuildChain(in); len(c.Events) != 2 {
		t.Fatal(c)
	}
	in.Anchor.IBKRCloseID = ""
	in.Anchor.Fees = -1
	if c := BuildChain(in); len(c.Events) != 2 || *c.Summary.Net != 401 {
		t.Fatal(c)
	}
	in.Anchor.IBKRRealized = chainNumber(0)
	if c := BuildChain(in); c.Status != "missing_open" || len(c.Events) != 1 || *c.Summary.Net != 0 || c.Closings[0].Lots[0].Net != nil {
		t.Fatal(c)
	}
	in.Anchor.IBKRRealized = nil
	in.Anchor.Entry = 0
	if c := BuildChain(in); c.Summary.Net != nil {
		t.Fatal(c)
	}
}

func TestChainCycles(t *testing.T) {
	t.Run("review cycle with multiple opening lots", func(t *testing.T) {
		for _, short := range []bool{false, true} {
			in := sampleChain(t, short, 3, 2, -2, -3)
			a, b := in.Lots[0].ClosingLot().Key(), in.Lots[2].ClosingLot().Key()
			cycles := ReviewCycles(in, []string{a, b})
			if len(cycles) != 2 || cycles[a].Key == "" || cycles[a].Key != cycles[b].Key || cycles[a].Status != "closed" {
				t.Fatal(cycles)
			}
		}
	})
	for _, short := range []bool{true, false} {
		in := sampleChain(t, short, 3, 2, -3, -2, 1)
		for _, l := range in.Lots {
			in.Anchor = l
			for _, in.Open = range []bool{true, false} {
				c := BuildChain(in)
				if c.Status != "closed" || len(c.Events) != 4 || c.Events[3].Role != "exit" || *c.Events[2].After != 2 || *c.Summary.Peak != 5 {
					t.Fatalf("%+v", c)
				}
			}
		}
	}
	in := sampleChain(t, false, 3, 2, -2, -3)
	c := BuildChain(in)
	if c.Status != "closed" || *c.Summary.Net != 3840 || *c.Summary.Days != 28 || *c.Summary.Entry != 25.2 || *c.Summary.Exit != 33 || len(c.Closings[1].Lots) != 2 {
		t.Fatal(c)
	}
	for i, v := range []float64{28, 25.2, 70. / 3} {
		if *c.Events[i].Cost != v {
			t.Fatal(c)
		}
	}
	if c.Events[3].Cost != nil || *c.Closings[1].Lots[0].Net+*c.Closings[1].Lots[1].Net != *c.Closings[1].Net {
		t.Fatal(c)
	}
	in.Snapshots = []ChainSnapshot{{"2026-03-30", 0}}
	if c := BuildChain(in); c.Status != "closed" || c.Evidence.Basis != "reverse_checked" {
		t.Fatal(c)
	}
	in.Lots = in.Lots[:1]
	if c := BuildChain(in); c.Status != "partial" || *c.Summary.Net != 376 || c.Evidence.Reasons[0] != "LEDGER_MISMATCH" {
		t.Fatal(c)
	}
}

func TestChainEvidence(t *testing.T) {
	t.Run("review evidence for ongoing positions", func(t *testing.T) {
		in := sampleChain(t, false, 7, -1, -1, -2)
		ref := in.Lots[1].ClosingLot().Key()
		if c := ReviewCycles(in, []string{ref})[ref]; c.Key != "" {
			t.Fatal(c)
		}
		in.Snapshots = append(in.Snapshots, ChainSnapshot{"2026-03-31", 3})
		if c := ReviewCycles(in, []string{ref})[ref]; c.Status != "open" || c.Through != "2026-03-31" || c.Key == "" {
			t.Fatal(c)
		}
		in.Archive.Issue = "GAP"
		if c := ReviewCycles(in, []string{ref})[ref]; c.Key != "" || c.Issue != "GAP" {
			t.Fatal(c)
		}
	})
	in := sampleChain(t, false, 10, -4)
	if c := BuildChain(in); c.Status != "partial" {
		t.Fatal(c)
	}
	in.Snapshots = append(in.Snapshots, ChainSnapshot{"2026-03-17", 6})
	if c := BuildChain(in); c.Status != "open" || *c.Summary.Remaining != 6 || *c.Events[0].Qty != 10 || c.Events[0].Matched != 4 || c.Evidence.AsOf != "2026-03-17" {
		t.Fatal(c)
	}
	for _, code := range []string{"GAP", "BACKFILL_ACTIVE"} {
		in.Archive.Issue = code
		if c := BuildChain(in); c.Summary.Remaining != nil || c.Evidence.Reasons[0] != code {
			t.Fatal(c)
		}
	}
	in.Archive.Issue = ""
	in.Snapshots[1].SignedQty = 7
	if c := BuildChain(in); c.Status != "partial" || c.Evidence.Reasons[0] != "SNAPSHOT_CONFLICT" {
		t.Fatal(c)
	}
	in.Snapshots = in.Snapshots[:1]
	in.Archive.Fills[1].Position = "C;O"
	if c := BuildChain(in); c.Status != "partial" {
		t.Fatal(c)
	}
	in.Archive.Fills[1].Trade.Quantity = 11
	if c := BuildChain(in); c.Status != "partial" {
		t.Fatal(c)
	}
	in = sampleChain(t, true, 2, -2)
	in.Archive.Fills[1].Settlement = true
	if c := BuildChain(in); c.Status != "partial" {
		t.Fatal(c)
	}
	in.Archive.Fills[1].Realized = "0"
	in.Lots[0].IBKRRealized = chainNumber(0)
	in.Lots[0].IBKROpenID = ""
	in.Anchor = in.Lots[0]
	if c := BuildChain(in); c.Status != "closed" || c.Events[1].Kind != "settlement" || *c.Summary.Net != 0 {
		t.Fatal(c)
	}
}

func TestChainReversal(t *testing.T) {
	in := sampleChain(t, false, 2, -2)
	f := &in.Archive.Fills[1]
	f.Position = "C;O"
	f.Trade.Quantity = 5
	if c := BuildChain(in); c.Status != "closed" || *c.Events[1].Qty != 2 || *c.Events[1].ExecutionQty != 5 {
		t.Fatal(c)
	}
	in.Snapshots = []ChainSnapshot{{"2026-03-31", -3}}
	if c := BuildChain(in); c.Status != "partial" || c.Evidence.Reasons[0] != "ORDER_UNKNOWN" {
		t.Fatal(c)
	}
}
