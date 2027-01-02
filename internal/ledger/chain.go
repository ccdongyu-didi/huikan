package ledger

import (
	"encoding/json"
	"sort"
	"strings"
)

// ChainLot is a persisted match, never a raw broker execution.
type ChainLot struct {
	Trade
	Account, Rating string
	Tags            json.RawMessage
}
type ChainInput struct {
	Anchor    ChainLot
	Open      bool
	Target    string
	Lots      []ChainLot
	Archive   ChainArchive
	Snapshots []ChainSnapshot
}
type ChainArchive struct {
	From, To, Issue, Contract string
	Fills                     []Execution
}
type ChainSnapshot struct {
	Date      string
	SignedQty float64
}

type ChainEvidence struct {
	Target   string   `json:"targetDate"`
	AsOf     string   `json:"asOf,omitempty"`
	From     string   `json:"coverageFrom,omitempty"`
	To       string   `json:"coverageTo,omitempty"`
	Basis    string   `json:"basis"`
	Snapshot string   `json:"snapshotDate,omitempty"`
	Reasons  []string `json:"reasons"`
}
type ChainEvent struct {
	Key          string   `json:"key"`
	Date         string   `json:"date"`
	Time         string   `json:"time,omitempty"`
	Action       string   `json:"action"`
	Kind         string   `json:"kind"`
	Role         string   `json:"role,omitempty"`
	Qty          *float64 `json:"qty"`
	ExecutionQty *float64 `json:"executionQty,omitempty"`
	Matched      float64  `json:"matchedQty"`
	Price        float64  `json:"price"`
	After        *float64 `json:"qtyAfter"`
	Cost         *float64 `json:"avgCostAfter"`
}
type Contribution struct {
	ID   string   `json:"lotId"`
	Open string   `json:"openEventKey,omitempty"`
	Qty  float64  `json:"qty"`
	Fees *float64 `json:"netFeesUSD"`
	Net  *float64 `json:"netRealizedUSD"`
}
type ChainClosing struct {
	Key    string          `json:"key"`
	Event  string          `json:"eventKey"`
	Net    *float64        `json:"netRealizedUSD"`
	Source string          `json:"source"`
	Rating string          `json:"rating"`
	Tags   json.RawMessage `json:"tags"`
	Lots   []Contribution  `json:"lots"`
}
type ChainSummary struct {
	Scope     string   `json:"scope"`
	Start     string   `json:"startDate,omitempty"`
	End       string   `json:"endDate,omitempty"`
	Days      *int     `json:"days"`
	Count     int      `json:"eventCount"`
	Opened    *float64 `json:"openedQty"`
	Closed    *float64 `json:"closedQty"`
	Peak      *float64 `json:"peakQty"`
	Remaining *float64 `json:"remainingQty"`
	Entry     *float64 `json:"avgEntry"`
	Exit      *float64 `json:"avgExit"`
	Net       *float64 `json:"netRealizedUSD"`
	Known     int      `json:"knownClosings"`
	Closings  int      `json:"closingCount"`
}
type Chain struct {
	Version int `json:"schemaVersion"`
	Anchor  struct {
		ID      string  `json:"lotId"`
		Event   string  `json:"event"`
		Key     string  `json:"eventKey"`
		Closing string  `json:"closingKey"`
		Matched float64 `json:"matchedQty"`
	} `json:"anchor"`
	Account  string `json:"account"`
	Contract struct {
		Asset      string  `json:"asset"`
		Side       string  `json:"side"`
		Type       string  `json:"optionType"`
		Strike     float64 `json:"strike"`
		Expiration string  `json:"expiration"`
		Multiplier float64 `json:"multiplier"`
		Currency   string  `json:"currency"`
	} `json:"contract"`
	Status   string         `json:"status"`
	Evidence ChainEvidence  `json:"evidence"`
	Summary  ChainSummary   `json:"summary"`
	Events   []ChainEvent   `json:"events"`
	Closings []ChainClosing `json:"closings"`
}

func (t Trade) OpeningKey() string { return chainOpen(t) }
func chainOpen(t Trade) string {
	if t.OpenDate == "" || t.Entry <= 0 || t.IBKRRealized != nil {
		return ""
	}
	if t.IBKROpenID != "" && t.IBKRCloseID != "" {
		return "open:" + t.IBKROpenID
	}
	return "entry:" + t.ID
}
func sameOption(a, b Trade) bool {
	return a.Asset == b.Asset && a.Strike == b.Strike && a.OptionType == b.OptionType && a.Expiration == b.Expiration && a.Multiplier == b.Multiplier
}

// Traverse only actual matching edges. The two ends have distinct namespaces,
// even when an execution both closes and reverses a position.
func linkedLots(a ChainLot, lots []ChainLot) []ChainLot {
	if a.IBKRCloseID == "" {
		return []ChainLot{a}
	}
	edges := map[string][]int{}
	for i, l := range lots {
		if l.Account != a.Account || l.IBKRCloseID == "" || !sameOption(a.Trade, l.Trade) || a.Side != l.Side {
			continue
		}
		// A legacy close key still identifies its constituent lots. Without
		// an account mapping, never follow a shared open into another close.
		if a.Account == "" && (l.IBKRCloseID != a.IBKRCloseID || l.Date != a.Date || l.Exit != a.Exit) {
			continue
		}
		for _, k := range []string{chainOpen(l.Trade), l.ClosingLot().Key()} {
			if k != "" {
				edges[k] = append(edges[k], i)
			}
		}
	}
	queue := []string{a.ClosingLot().Key()}
	seen := map[string]bool{}
	var result []ChainLot
	for len(queue) > 0 {
		k := queue[0]
		queue = queue[1:]
		for _, i := range edges[k] {
			l := lots[i]
			if seen[l.ID] {
				continue
			}
			seen[l.ID] = true
			result = append(result, l)
			queue = append(queue, chainOpen(l.Trade), l.ClosingLot().Key())
		}
		delete(edges, k)
	}
	return result
}

func chainNumber(n float64) *float64 { return &n }
func eventAction(side string, open bool) string {
	if (side == "long") == open {
		return "buy"
	}
	return "sell"
}

func matchedEvents(lots []ChainLot) []ChainEvent {
	index := map[string]int{}
	var events []ChainEvent
	for _, l := range lots {
		for _, open := range []bool{true, false} {
			e := ChainEvent{Key: l.ClosingLot().Key(), Date: l.Date, Kind: "close", Price: l.Exit, Action: eventAction(l.Side, open)}
			if open {
				e.Key = chainOpen(l.Trade)
				if e.Key == "" {
					continue
				}
				e.Date, e.Kind, e.Price = l.OpenDate, "open", l.Entry
				if _, tm, ok := strings.Cut(l.OpenedAt, "T"); ok {
					e.Time = tm
				}
			}
			if i, ok := index[e.Key]; ok {
				events[i].Matched += l.Quantity
				continue
			}
			e.Matched = l.Quantity
			index[e.Key] = len(events)
			events = append(events, e)
		}
	}
	sort.Slice(events, func(i, j int) bool {
		a, b := events[i], events[j]
		if a.Date != b.Date {
			return a.Date < b.Date
		}
		if a.Kind != b.Kind {
			return a.Kind == "open"
		}
		if a.Time != b.Time {
			return a.Time < b.Time
		}
		return a.Key < b.Key
	})
	return events
}

func (out *Chain) summarize(lots []ChainLot) {
	s := &out.Summary
	s.Count = len(out.Events)
	if s.Scope == "cycle" {
		var opened, closed, peak, in, exit float64
		for _, e := range out.Events {
			peak = max(peak, *e.After)
			if e.Kind == "open" {
				opened += *e.Qty
				in += *e.Qty * e.Price
			} else {
				closed += *e.Qty
				exit += *e.Qty * e.Price
			}
		}
		s.Start, s.End = out.Events[0].Date, out.Evidence.AsOf
		if days, ok := calendarDays(s.Start, s.End); ok {
			s.Days = &days
		}
		s.Opened, s.Closed, s.Peak = &opened, &closed, &peak
		s.Remaining = out.Events[s.Count-1].After
		if opened > 0 {
			s.Entry = chainNumber(in / opened)
		}
		if closed > 0 {
			s.Exit = chainNumber(exit / closed)
		}
	}
	groups := map[string][]ChainLot{}
	for _, l := range lots {
		k := l.ClosingLot().Key()
		groups[k] = append(groups[k], l)
	}
	for _, e := range out.Events {
		if e.Kind == "open" {
			continue
		}
		group := groups[e.Key]
		c := ChainClosing{Key: e.Key, Event: e.Key, Source: "unknown"}
		var net float64
		known := len(group) > 0
		for _, l := range group {
			lot := l.ClosingLot()
			c.Rating, c.Tags = l.Rating, l.Tags
			part := Contribution{ID: l.ID, Open: chainOpen(l.Trade), Qty: l.Quantity}
			switch {
			case l.IBKRRealized != nil:
				known = known && len(group) == 1
				c.Source = "broker"
			case l.Entry > 0 && l.Multiplier > 0 && (l.Side == "short" || l.Side == "long"):
				part.Net, part.Fees = chainNumber(lot.NetPnL), chainNumber(l.Fees)
				c.Source = "lots"
			default:
				known = false
			}
			net += lot.NetPnL
			c.Lots = append(c.Lots, part)
		}
		if known {
			c.Net = &net
			if s.Net == nil {
				s.Net = chainNumber(0)
			}
			*s.Net += net
			s.Known++
		} else {
			c.Source = "unknown"
		}
		out.Closings = append(out.Closings, c)
	}
	s.Closings = len(out.Closings)
}

func BuildChain(input ChainInput) Chain {
	a := input.Anchor
	out := Chain{Version: 1, Account: a.Account, Status: "partial"}
	out.Anchor.ID, out.Anchor.Closing, out.Anchor.Matched = a.ID, a.ClosingLot().Key(), a.Quantity
	out.Anchor.Event, out.Anchor.Key = "close", out.Anchor.Closing
	if input.Open {
		out.Anchor.Event, out.Anchor.Key = "open", chainOpen(a.Trade)
	}
	c := &out.Contract
	c.Asset, c.Side, c.Type, c.Strike, c.Expiration, c.Multiplier, c.Currency = a.Asset, a.Side, a.OptionType, a.Strike, a.Expiration, a.Multiplier, "USD"
	out.Evidence = ChainEvidence{Target: input.Target, From: input.Archive.From, To: input.Archive.To, Basis: "matches_only", Reasons: []string{}}
	out.Summary.Scope = "linked"
	if a.IBKRCloseID == "" || a.Account == "" {
		out.Summary.Scope = "record"
		out.Evidence.Basis = "record_only"
	}
	lots := linkedLots(a, input.Lots)
	events := matchedEvents(lots)
	issue := input.Archive.Issue
	if issue == "" {
		if a.Account == "" && a.IBKRCloseID != "" {
			issue = "MISSING_ACCOUNT"
		} else if len(input.Archive.Fills) == 0 {
			issue = "NO_ARCHIVE"
		} else {
			cycle, errCode := replayChain(input, out.Anchor.Key, lots)
			issue = errCode
			if issue == "" {
				out.Status, out.Summary.Scope = cycle.status, "cycle"
				out.Evidence.Basis, out.Evidence.Snapshot, out.Evidence.AsOf = cycle.basis, cycle.snapshot, cycle.end
				if cycle.status == "open" && cycle.end < input.Target {
					out.Evidence.Reasons = append(out.Evidence.Reasons, "STALE_SNAPSHOT")
				}
				events, lots = cycle.events, cycle.lots
			}
		}
	}
	if issue != "" {
		out.Evidence.Reasons = append(out.Evidence.Reasons, issue)
		if chainOpen(a.Trade) == "" {
			out.Status = "missing_open"
			out.Evidence.Reasons = append(out.Evidence.Reasons, "MISSING_OPEN")
		}
		for i := 1; i < len(events); i++ {
			if events[i-1].Date == events[i].Date && (events[i-1].Time == "" || events[i].Time == "") {
				out.Evidence.Reasons = append(out.Evidence.Reasons, "ORDER_UNKNOWN")
				break
			}
		}
	}
	out.Events = events
	out.summarize(lots)
	return out
}
