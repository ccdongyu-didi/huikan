package ledger

import (
	"fmt"
	"math"
	"testing"
	"time"
)

func reviewCycleSample(t *testing.T, short, swap bool, initial int) ChainInput {
	t.Helper()
	day := time.Date(2026, 3, 4, 0, 0, 0, 0, time.UTC)
	in := ChainInput{Target: "2026-03-04", Archive: ChainArchive{Contract: "con", From: "2026-03-04", To: "2026-03-04"}, Snapshots: []ChainSnapshot{{"2026-03-03", 0}, {"2026-03-04", 0}}}
	for i, q := range []int{initial, -1, -2, 2, -(initial - 1), 2, -1, -1} {
		id := i
		if swap && (i == 2 || i == 3) {
			id = 5 - i
		}
		f := Execution{ID: fmt.Sprint(id), Contract: "con", Account: "A", Price: "1", Action: "BUY", Position: "O",
			At:    day.Add(time.Duration([]int{540, 600, 720, 720, 780, 840, 870, 900}[i]) * time.Minute),
			Trade: Trade{Asset: "SPY", Side: "long", Strike: 500, Expiration: "2026-04-17", Date: "2026-03-04", Multiplier: 100, Quantity: math.Abs(float64(q)), OptionType: "call"}}
		if short {
			f.Trade.Side = "short"
		}
		if q < 0 {
			f.Position = "C"
		}
		if (q < 0) != short {
			f.Action = "SELL"
		}
		in.Archive.Fills = append(in.Archive.Fills, f)
	}
	matches, _, pending, err := MatchFIFO(in.Archive.Fills, day)
	if err != nil || len(pending) > 0 {
		t.Fatal(err, pending)
	}
	for _, m := range matches {
		m.IBKRCloseID = m.CloseID
		in.Lots = append(in.Lots, ChainLot{Trade: m.Trade, Account: m.Account})
	}
	return in
}

func TestReviewSameSecondCycles(t *testing.T) {
	ref := func(id string) string { return "close:" + CloseKey("A", id) }
	for _, short := range []bool{false, true} {
		for _, swap := range []bool{false, true} {
			for _, afterOnly := range []bool{false, true} {
				in := reviewCycleSample(t, short, swap, 3)
				if afterOnly {
					in.Snapshots = in.Snapshots[1:]
				}
				for _, entry := range []string{"6", "7"} {
					for _, l := range in.Lots {
						if l.ClosingLot().Key() == ref(entry) {
							in.Anchor = l
						}
					}
					// Ineligible, already grouped or hidden morning fills remain in the evidence.
					got := ReviewCycles(in, []string{ref(entry), ref("1"), ref("4")})
					if got[ref("1")].Issue != "ORDER_UNKNOWN" || got[ref("4")].Issue != "ORDER_UNKNOWN" || got[ref("6")].Key == "" || got[ref("6")] != got[ref("7")] || got[ref("7")].Status != "closed" {
						t.Fatalf("short %t, swapped %t, closing only %t: %+v", short, swap, afterOnly, got)
					}
				}
				in.Snapshots = nil
				if got := ReviewCycles(in, []string{ref("6")}); got[ref("6")].Issue != "UNKNOWN_BASELINE" {
					t.Fatal(got)
				}
			}
			stable := reviewCycleSample(t, short, swap, 4)
			stable.Anchor = stable.Lots[0]
			if got := ReviewCycles(stable, []string{ref("1")}); got[ref("1")].Key == "" || got[ref("1")] != got[ref("4")] {
				t.Fatal(got)
			}
			stable.Snapshots[1].SignedQty = 1
			if got := ReviewCycles(stable, []string{ref("6")}); got[ref("6")].Issue != "SNAPSHOT_CONFLICT" {
				t.Fatal(got)
			}
			crossed := reviewCycleSample(t, short, swap, 3)
			crossed.Anchor = crossed.Lots[len(crossed.Lots)-1]
			crossed.Lots[0].IBKROpenID = CloseKey("A", "5")
			if got := ReviewCycles(crossed, []string{ref("6")}); got[ref("6")].Key != "" {
				t.Fatal("cross-boundary lot", got)
			}
		}
	}
}
