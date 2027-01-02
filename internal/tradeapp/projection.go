package tradeapp

import (
	"huikan/internal/ledger"
	"huikan/internal/review"
	"sort"
	"strings"
)

type Fact struct {
	ledger.Trade
	Account string
	Rating  string
	Version int64
}
type Book struct {
	Closings map[string]*Closing
	Order    []string
	Facts    map[string]Fact
	groups   map[string]*review.Group
}
type Point struct {
	Date   string `json:"date"`
	Side   string `json:"side"`
	Kind   string `json:"kind"`
	Symbol string `json:"symbol"`
}

func points(cs []*ledger.ReviewClosing) []Point {
	out := []Point{}
	seen := map[Point]bool{}
	add := func(p Point) {
		if !seen[p] {
			out = append(out, p)
			seen[p] = true
		}
	}
	for _, c := range cs {
		for _, t := range c.Lots {
			if t.ReviewNet() == nil {
				continue
			}
			sym := strings.ToUpper(t.Asset)
			if t.OpeningKey() != "" {
				add(Point{t.OpenDate, t.Side, "open", sym})
			}
			add(Point{t.Date, t.Side, "close", sym})
		}
	}
	return out
}

type Closing struct {
	Points []Point `json:"points"`
	Note   string  `json:"note"`
	*ledger.ReviewClosing
	LotIDs []string       `json:"lotIds"`
	Values ledger.Metrics `json:"values"`
}
type Transaction struct {
	Points []Point `json:"points"`
	ledger.Metrics
	Key         string                  `json:"key"`
	Kind        string                  `json:"kind"`
	Date        string                  `json:"date"`
	Title       string                  `json:"title"`
	Assets      []string                `json:"assets"`
	Asset       string                  `json:"asset"`
	Side        string                  `json:"side"`
	OptionType  string                  `json:"optionType"`
	Expiration  string                  `json:"expiration"`
	Strike      *float64                `json:"strike"`
	Multiplier  *float64                `json:"multiplier"`
	Rating      string                  `json:"rating"`
	ClosingRefs []string                `json:"closingRefs"`
	Group       *review.Group           `json:"group,omitempty"`
	Partial     bool                    `json:"partial"`
	Members     []*ledger.ReviewClosing `json:"-"`
}
type Filter struct {
	From, To, Account, Asset, Side, OptionType, Result string
	Refs                                               map[string]bool
	OptionsOnly                                        bool
}

func (f Filter) Matches(c *Closing) bool {
	return (!f.OptionsOnly || c.Values.Eligible) && (f.Refs == nil || f.Refs[c.Ref]) && (f.Account == "" || c.Account == f.Account) && (f.From == "" || c.Date >= f.From) && (f.To == "" || c.Date <= f.To) && (f.Asset == "" || strings.EqualFold(c.Asset, f.Asset)) && (f.Side == "" || c.Side == f.Side) && (f.OptionType == "" || c.OptionType == f.OptionType)
}
func NewBook(facts []Fact, groups []*review.Group) (*Book, error) {
	b := &Book{Closings: map[string]*Closing{}, Facts: map[string]Fact{}, groups: map[string]*review.Group{}}
	index := map[string]*ledger.ReviewClosing{}
	for _, f := range facts {
		if _, ok := b.Facts[f.ID]; ok {
			return nil, review.ErrStale
		}
		b.Facts[f.ID] = f
		ref := f.ClosingLot().Key()
		if index[ref] == nil {
			b.Order = append(b.Order, ref)
		}
		ledger.AppendReviewLot(index, f.Trade, f.Account)
	}
	for ref, c := range index {
		if c.Conflict {
			return nil, review.ErrStale
		}
		order := func(t ledger.Trade) string {
			if t.OpenedAt != "" {
				return t.OpenedAt
			}
			if t.OpenDate != "" {
				return t.OpenDate + "T~"
			}
			return "~"
		}
		sort.Slice(c.Lots, func(i, j int) bool {
			a, z := c.Lots[i], c.Lots[j]
			if order(a) != order(z) {
				return order(a) < order(z)
			}
			return a.ID < z.ID
		})
		row := &Closing{ReviewClosing: c, Values: ledger.TransactionMetrics([]*ledger.ReviewClosing{c})}
		notes := []string{}
		seen := map[string]bool{}
		for _, t := range c.Lots {
			if t.Note != "" && !seen[t.Note] {
				notes = append(notes, t.Note)
				seen[t.Note] = true
			}
			row.LotIDs = append(row.LotIDs, t.ID)
		}
		row.Note = strings.Join(notes, " / ")
		row.Points = points([]*ledger.ReviewClosing{c})
		b.Closings[ref] = row
	}
	ids := map[string]bool{}
	for _, saved := range groups {
		group := *saved
		g := &group
		g.LotIDs = nil
		if g.Status != review.Active {
			continue
		}
		if g.ID == "" || ids[g.ID] || !g.ValidSize() {
			return nil, review.ErrStale
		}
		ids[g.ID] = true
		for _, ref := range g.Members {
			c := b.Closings[ref]
			if c == nil || b.groups[ref] != nil || c.Date != g.Date || g.Account != c.Account || strings.HasPrefix(ref, "close:") != (g.Account != "") {
				return nil, review.ErrStale
			}
			if g.Automatic && len(c.LotIDs) < 2 {
				return nil, review.ErrStale
			}
			g.LotIDs = append(g.LotIDs, c.LotIDs...)
			b.groups[ref] = g
		}
	}
	return b, nil
}
func (b *Book) Key(ref string) string {
	if g := b.groups[ref]; g != nil {
		return "group:" + g.ID
	}
	return ref
}

// Originals keeps the exact historical or explicit closing identity.
func (b Book) Originals(f Filter) []*Transaction {
	b.groups = nil
	return b.Select(f)
}
func (b *Book) Membership(ref string) []string {
	if g := b.groups[ref]; g != nil {
		return g.Members
	}
	return []string{ref}
}

// Select resolves ownership before applying scope. No result filter or page
// limit can remove losses from a winner, or split a closing into its lots.
func (b *Book) Select(f Filter) []*Transaction {
	out := []*Transaction{}
	byKey := map[string]*Transaction{}
	for _, ref := range b.Order {
		c := b.Closings[ref]
		if !f.Matches(c) {
			continue
		}
		k := b.Key(ref)
		u := byKey[k]
		if u == nil {
			u = &Transaction{Key: k, Kind: "closing", Date: c.Date, Side: c.Side, OptionType: c.OptionType, Group: b.groups[ref], Rating: b.Facts[c.LotIDs[0]].Rating}
			byKey[k] = u
			out = append(out, u)
		}
		u.ClosingRefs = append(u.ClosingRefs, ref)
		u.Members = append(u.Members, c.ReviewClosing)
	}
	result := out[:0]
	for _, u := range out {
		c := u.Members[0]
		u.Metrics = ledger.TransactionMetrics(u.Members)
		if f.Result != "" && (u.Net == nil || !(f.Result == "win" && *u.Net > 0 || f.Result == "loss" && *u.Net < 0 || f.Result == "flat" && *u.Net == 0)) {
			continue
		}
		assets := map[string]bool{}
		for _, m := range u.Members {
			assets[m.Asset] = true
			if u.Side != m.Side {
				u.Side = ""
			}
			if u.OptionType != m.OptionType {
				u.OptionType = ""
			}
		}
		for a := range assets {
			u.Assets = append(u.Assets, a)
		}
		sort.Strings(u.Assets)
		u.Asset = strings.Join(u.Assets, " / ")
		if u.Contracts == 1 {
			u.Strike = &c.Strike
			u.Multiplier = &c.Multiplier
			u.Expiration = c.Expiration
		}
		if g := u.Group; g != nil {
			u.Kind = "group"
			u.Rating = g.Rating
			u.Title = g.Name
			if u.Title == "" {
				symbols := u.Asset
				if len(u.Assets) > 2 {
					symbols = strings.Join(u.Assets[:2], " / ") + " 等"
				}
				u.Title = symbols + " · " + strings.ReplaceAll(g.Date[min(5, len(g.Date)):], "-", "/")
			}
			if len(g.Members) != len(u.Members) {
				u.Partial = true
				u.Group = nil
				u.Title = "分组 · 仅范围内"
				u.Rating = ""
			}
		}
		u.Points = points(u.Members)
		result = append(result, u)
	}
	return result
}
