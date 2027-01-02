package ledger

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
)

// A mixed second can touch zero under some order iff the two extreme
// positions straddle zero. Neither the input order nor the broker ID proves
// which trade came first. pos has already been reconciled to all snapshots.
func reviewWindow(in ChainInput, fills []Execution, pos []float64, first, last int, sign float64) string {
	at := map[string]int{}
	for i := 0; i < len(fills); {
		j := i
		buy, sell := 0., 0.
		for j < len(fills) && fills[j].At.Equal(fills[i].At) {
			f := fills[j]
			if f.At.IsZero() || f.Trade.Quantity <= 0 || !finite(f.Trade.Quantity) {
				return "ORDER_UNKNOWN"
			}
			switch f.Action {
			case "BUY":
				buy += f.Trade.Quantity
			case "SELL":
				sell += f.Trade.Quantity
			default:
				return "ORDER_UNKNOWN"
			}
			key := CloseKey(f.Account, f.ID)
			if _, dup := at[key]; dup {
				return "LEDGER_MISMATCH"
			}
			at[key] = j
			j++
		}
		b := pos[i] * sign
		if buy > 0 && sell > 0 && b-sell <= 0 && b+buy >= 0 {
			if i <= last && j > first {
				return "ORDER_UNKNOWN"
			}
		}
		if b+buy-sell != pos[j]*sign {
			return "SNAPSHOT_CONFLICT"
		}
		i = j
	}
	// Crossing an entry/exit boundary requires a flat balance or a verified
	// reversal. An arbitrary intra-second zero is not a new baseline.
	if pos[first] != 0 && fills[first].Position != "C;O" {
		return "UNKNOWN_BASELINE"
	}
	if pos[last+1] < 0 && fills[last].Position != "C;O" {
		return "ORDER_UNKNOWN"
	}
	for _, lot := range in.Lots {
		if lot.Account != in.Anchor.Account || !sameOption(in.Anchor.Trade, lot.Trade) {
			continue
		}
		a, knownOpen := at[lot.IBKROpenID]
		z, knownClose := at[lot.IBKRCloseID]
		if knownOpen && knownClose && (a < first && z >= first || a <= last && z > last) {
			return "LEDGER_MISMATCH"
		}
	}
	return ""
}

type ReviewCycle struct {
	Key, Proof, Status, Through, Issue string
}

// ReviewCycles reuses the full contract history for all requested closings,
// including fills already assigned elsewhere. Only afterward does the caller
// intersect a verified cycle with the user's unassigned same-day references.
func ReviewCycles(in ChainInput, refs []string) map[string]ReviewCycle {
	out := map[string]ReviewCycle{}
	anchors := map[string]ChainLot{}
	for _, l := range in.Lots {
		if l.Account == in.Anchor.Account && l.Side == in.Anchor.Side {
			anchors[l.ClosingLot().Key()] = l
		}
	}
	in.Snapshots = slices.Clone(in.Snapshots)
	in.Archive.Fills = slices.Clone(in.Archive.Fills)
	sortExecutions(in.Archive.Fills)
	for _, ref := range refs {
		if _, ok := out[ref]; ok {
			continue
		}
		l, ok := anchors[ref]
		issue := in.Archive.Issue
		if issue == "" && (!ok || !sameOption(l.Trade, in.Anchor.Trade) || l.IBKRCloseID == "") {
			issue = "LEDGER_MISMATCH"
		}
		if issue == "" && len(in.Snapshots) == 0 {
			issue = "UNKNOWN_BASELINE"
		}
		if issue != "" {
			out[ref] = ReviewCycle{Issue: issue}
			continue
		}
		in.Anchor = l
		cycle, problem := replayChecked(in, ref, linkedLots(l, in.Lots), true)
		if problem != "" {
			out[ref] = ReviewCycle{Issue: problem}
			continue
		}
		if len(cycle.events) < 2 || cycle.status == "open" && cycle.end < l.Date {
			out[ref] = ReviewCycle{Issue: "UNKNOWN_BASELINE"}
			continue
		}
		first := cycle.events[0]
		// No note, rating or tag participates in the proof or suggestion identity.
		data, _ := json.Marshal([]any{in.Archive.Contract, in.Archive.From, in.Archive.To, in.Snapshots, cycle.basis, cycle.snapshot, cycle.events})
		verified := ReviewCycle{
			Key:    fmt.Sprintf("%q/%q/%s/%s", l.Account, in.Archive.Contract, l.Side, first.Key),
			Status: cycle.status, Through: cycle.end, Proof: fmt.Sprintf("%x", sha256.Sum256(data)),
		}
		for _, x := range cycle.lots {
			out[x.ClosingLot().Key()] = verified
		}
	}
	return out
}
