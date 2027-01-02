package ledger

import (
	"math"
	"sort"
	"strconv"
)

type chainCycle struct {
	status, basis, snapshot, end string
	events                       []ChainEvent
	lots                         []ChainLot
}

// Only a signed, contract-specific snapshot can determine the offset of the
// running sum. A zero in the unanchored sum proves nothing about inventory.
func replayChain(in ChainInput, anchor string, linked []ChainLot) (chainCycle, string) {
	return replayChecked(in, anchor, linked, false)
}

func replayChecked(in ChainInput, anchor string, linked []ChainLot, review bool) (chainCycle, string) {
	var empty chainCycle
	a := in.Anchor
	arc := in.Archive
	var fills []Execution
	for _, f := range arc.Fills {
		if f.Account == a.Account && f.Contract == arc.Contract && f.Trade.Date >= arc.From && f.Trade.Date <= arc.To {
			if !sameOption(a.Trade, f.Trade) {
				return empty, "LEDGER_MISMATCH"
			}
			fills = append(fills, f)
		}
	}
	sortExecutions(fills)
	sign := 1.
	if a.Side == "short" {
		sign = -1
	}
	pos := make([]float64, len(fills)+1)
	at := -1
	for i, f := range fills {
		if i > 0 && f.Trade.Date < fills[i-1].Trade.Date {
			return empty, "ORDER_UNKNOWN"
		}
		delta := f.Trade.Quantity
		if f.Action == "SELL" {
			delta = -delta
		}
		pos[i+1] = pos[i] + delta*sign
		id := CloseKey(f.Account, f.ID)
		if anchor == "open:"+id || anchor == "close:"+id {
			at = i
		}
	}
	if at < 0 {
		return empty, "LEDGER_MISMATCH"
	}
	if len(in.Snapshots) == 0 {
		return empty, "UNKNOWN_BASELINE"
	}
	snaps := in.Snapshots
	sort.Slice(snaps, func(i, j int) bool { return snaps[i].Date < snaps[j].Date })
	// A reporting day includes every execution on that day.
	consumed := func(date string) int {
		return sort.Search(len(fills), func(i int) bool { return fills[i].Trade.Date > date })
	}
	ref := snaps[len(snaps)-1]
	offset := ref.SignedQty*sign - pos[consumed(ref.Date)]
	for i := range pos {
		pos[i] += offset
	}
	for _, s := range snaps {
		if s.Date > arc.To || pos[consumed(s.Date)] != s.SignedQty*sign {
			return empty, "SNAPSHOT_CONFLICT"
		}
	}
	before, after := pos[at], pos[at+1]
	if max(before, after) <= 0 || (after > before) != in.Open {
		return empty, "LEDGER_MISMATCH"
	}
	first := at
	for first > 0 && pos[first] > 0 {
		first--
	}
	if pos[first] > 0 {
		return empty, "UNKNOWN_BASELINE"
	}
	last := at
	for last+1 < len(fills) && pos[last+1] > 0 {
		last++
	}
	cycle := chainCycle{basis: "reverse_checked", snapshot: ref.Date, status: "closed", end: fills[last].Trade.Date}
	if pos[last+1] > 0 {
		cycle.status, cycle.end = "open", ref.Date
		if ref.Date < fills[at].Trade.Date || ref.SignedQty*sign <= 0 || ref.Date >= a.Expiration {
			return empty, "UNKNOWN_BASELINE"
		}
		last = consumed(ref.Date) - 1
	}
	for _, s := range snaps {
		if s.Date < fills[first].Trade.Date && s.SignedQty == 0 && consumed(s.Date) <= first {
			cycle.basis, cycle.snapshot = "prior_flat", s.Date
		}
	}
	if cycle.basis == "reverse_checked" && ref.Date < fills[first].Trade.Date {
		return empty, "UNKNOWN_BASELINE"
	}
	// Check the path from the baseline to the selected cycle, including any
	// operations traversed backwards from a later snapshot.
	lo, hi := min(consumed(cycle.snapshot), first), max(consumed(cycle.snapshot), last+1)
	if review {
		if reason := reviewWindow(in, fills, pos, first, last, sign); reason != "" {
			return empty, reason
		}
		// The actual day-end snapshot supplied the signed offset above.
		// A confirmed flat second separates the FIFO queues on its two sides.
		lo, hi = first, last+1
	}
	for i := lo; i < hi; i++ {
		f := fills[i]
		b, n := pos[i], pos[i+1]
		if f.At.IsZero() {
			return empty, "ORDER_UNKNOWN"
		}
		if i > 0 && f.At.Equal(fills[i-1].At) && f.Action != fills[i-1].Action && (b == 0 || n == 0 || pos[i-1] == 0) {
			return empty, "ORDER_UNKNOWN"
		}
		switch f.Position {
		case "O":
			if b*n < 0 || math.Abs(n) <= math.Abs(b) {
				return empty, "SNAPSHOT_CONFLICT"
			}
		case "C":
			if b*n < 0 || math.Abs(n) >= math.Abs(b) {
				return empty, "SNAPSHOT_CONFLICT"
			}
		case "C;O":
			if b*n >= 0 || cycle.basis == "reverse_checked" {
				return empty, "ORDER_UNKNOWN"
			}
		default:
			return empty, "ORDER_UNKNOWN"
		}
	}
	// A close must have a surviving book entry. Reconcile each FIFO allocation
	// (not just the total), so deleted or edited rows cannot be resurrected.
	byClose := map[string][]ChainLot{}
	for _, l := range in.Lots {
		if l.Account == a.Account && l.Side == a.Side && sameOption(a.Trade, l.Trade) {
			k := l.ClosingLot().Key()
			byClose[k] = append(byClose[k], l)
		}
	}
	type purchase struct {
		key, date       string
		price, qty, fee float64
	}
	var queue []purchase
	var cost float64
	included := map[string]bool{}
	matched := map[string]float64{}
	for i := first; i <= last; i++ {
		f := fills[i]
		b, n := max(0, pos[i]), max(0, pos[i+1])
		qty := math.Abs(n - b)
		price, err := strconv.ParseFloat(f.Price, 64)
		if err != nil || !finite(price) {
			return empty, "LEDGER_MISMATCH"
		}
		e := ChainEvent{Date: f.Trade.Date, Time: f.At.Format("15:04:05"), Qty: chainNumber(qty), Price: price, After: chainNumber(n), Action: eventAction(a.Side, n > b)}
		if f.Position == "C;O" {
			e.ExecutionQty = chainNumber(f.Trade.Quantity)
		}
		id := CloseKey(f.Account, f.ID)
		if n > b {
			e.Kind, e.Role, e.Key = "open", "add", "open:"+id
			if b == 0 {
				e.Role = "establish"
			}
			queue = append(queue, purchase{e.Key, e.Date, price, qty, f.FeePerContract})
			cost += price * qty
		} else {
			e.Kind, e.Role, e.Key = "close", "reduce", "close:"+id
			if n == 0 {
				e.Role = "exit"
			}
			group := byClose[e.Key]
			if len(group) == 0 {
				return empty, "LEDGER_MISMATCH"
			}
			parts := map[string]ChainLot{}
			var total float64
			for _, l := range group {
				if l.Date != e.Date || l.Exit != price {
					return empty, "LEDGER_MISMATCH"
				}
				total += l.Quantity
				parts[chainOpen(l.Trade)] = l
				included[l.ID] = true
			}
			if total != qty || len(parts) != len(group) {
				return empty, "LEDGER_MISMATCH"
			}
			if f.Settlement {
				value, err := strconv.ParseFloat(f.Realized, 64)
				if err != nil || len(group) != 1 || group[0].IBKRRealized == nil || *group[0].IBKRRealized != value {
					return empty, "UNRESOLVED_SETTLEMENT"
				}
				e.Kind = "settlement"
			}
			for left := qty; left > 0; {
				if len(queue) == 0 {
					return empty, "UNKNOWN_BASELINE"
				}
				p := &queue[0]
				used := min(p.qty, left)
				if !f.Settlement {
					l, ok := parts[p.key]
					if !ok || l.Entry != p.price || l.OpenDate != p.date || l.Quantity != used || math.Abs(l.Fees-(p.fee+f.FeePerContract)*used) > 1e-7 {
						return empty, "LEDGER_MISMATCH"
					}
					matched[p.key] += used
				}
				cost -= used * p.price
				p.qty -= used
				left -= used
				if p.qty == 0 {
					queue = queue[1:]
				}
			}
			e.Matched = total
			cycle.lots = append(cycle.lots, group...)
		}
		if n > 0 {
			e.Cost = chainNumber(cost / n)
		}
		cycle.events = append(cycle.events, e)
	}
	for i, e := range cycle.events {
		if e.Kind == "open" {
			cycle.events[i].Matched = matched[e.Key]
		}
	}
	for _, l := range linked {
		if !included[l.ID] {
			return empty, "LEDGER_MISMATCH"
		}
	}
	return cycle, ""
}
