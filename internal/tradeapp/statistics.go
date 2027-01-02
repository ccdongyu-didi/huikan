package tradeapp

import (
	"sort"
	"strings"
)

type Statistics struct {
	Count        int      `json:"transactionCount"`
	Known        int      `json:"knownTradeCount"`
	Wins         int      `json:"winningCount"`
	Losses       int      `json:"losingCount"`
	Flat         int      `json:"flatCount"`
	Missing      int      `json:"missingTradeCount"`
	Pending      int      `json:"unratedCount"`
	Legacy       int      `json:"legacyCount"`
	Net          *float64 `json:"netPnLUSD"`
	Subtotal     *float64 `json:"knownNetPnLUSD"`
	WinRate      *float64 `json:"winRate"`
	Ratio        *float64 `json:"payoffRatio"`
	Infinite     bool     `json:"infiniteRatio"`
	Fees         *float64 `json:"feesUSD"`
	MissingFees  int      `json:"missingFeeLotCount"`
	Keys         []string `json:"keys,omitempty"`
	profit, loss float64
}

func accumulate(dest **float64, value *float64) {
	if value != nil {
		if *dest == nil {
			*dest = new(float64)
		}
		**dest += *value
	}
}
func (s *Statistics) Add(u *Transaction) {
	s.Count++
	if u.Rating == "" {
		s.Pending++
	}
	accumulate(&s.Subtotal, u.Known)
	accumulate(&s.Fees, u.Fees)
	s.MissingFees += u.MissingFees
	if u.Net == nil {
		s.Missing++
		s.Net = nil
		return
	}
	if s.Missing == 0 {
		s.Net = s.Subtotal
	}
	s.Known++
	switch {
	case *u.Net > 0:
		s.Wins++
		s.profit += *u.Net
	case *u.Net < 0:
		s.Losses++
		s.loss -= *u.Net
	default:
		s.Flat++
	}
	rate := float64(s.Wins) / float64(s.Known)
	s.WinRate = &rate
	s.Infinite = s.Wins > 0 && s.Losses == 0
	if s.Losses != 0 {
		ratio := s.profit / float64(max(1, s.Wins)) / (s.loss / float64(s.Losses))
		s.Ratio = &ratio
	}
}
func Stats(rows []*Transaction) Statistics {
	var s Statistics
	for _, row := range rows {
		s.Add(row)
	}
	return s
}
func Calendar(rows []*Transaction) map[string]*Statistics {
	out := map[string]*Statistics{}
	for _, u := range rows {
		for _, d := range []string{u.Date, u.Date[:min(len(u.Date), 7)]} {
			if out[d] == nil {
				out[d] = new(Statistics)
			}
			out[d].Add(u)
			out[d].Keys = append(out[d].Keys, u.Key)
		}
	}
	return out
}

type Contribution struct {
	Label   string   `json:"label"`
	Count   int      `json:"count"`
	PnL     *float64 `json:"pnl"`
	Refs    []string `json:"refs"`
	missing bool
}

func Contributions(rows []*Transaction, dimension string) []*Contribution {
	out := []*Contribution{}
	byName := map[string]*Contribution{}
	for _, u := range rows {
		seen := map[string]bool{}
		for _, c := range u.Members {
			name := c.Asset
			switch dimension {
			case "side":
				name = c.Side
			case "optionType":
				name = c.OptionType
			}
			v := byName[name]
			if v == nil {
				v = &Contribution{Label: name}
				byName[name] = v
				out = append(out, v)
			}
			if !seen[name] {
				v.Count++
				seen[name] = true
			}
			v.Refs = append(v.Refs, c.Ref)
			if c.NetPnL == nil {
				v.missing = true
				v.PnL = nil
			} else if !v.missing {
				accumulate(&v.PnL, c.NetPnL)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.PnL == nil) != (b.PnL == nil) {
			return a.PnL != nil
		}
		if a.PnL != nil && *a.PnL != *b.PnL {
			return *a.PnL < *b.PnL
		}
		return a.Label < b.Label
	})
	return out
}

type Drawdown struct {
	Covered   bool                       `json:"covered"`
	Unknown   int                        `json:"unknown"`
	Lifecycle *float64                   `json:"lifecycle"`
	InWindow  *float64                   `json:"inWindow"`
	OtherLots int                        `json:"otherLots"`
	Groups    map[string][]*Contribution `json:"groups"`
}

func (b *Book) DrawdownScope(filter Filter, matched, other []string, covered bool) (Filter, Drawdown) {
	f := Filter{From: filter.From, To: filter.To, OptionsOnly: true}
	d := Drawdown{Covered: covered, Groups: map[string][]*Contribution{}}
	known := map[string]bool{}
	for _, ids := range [][]string{matched, other} {
		for _, id := range ids {
			known["close:"+id] = true
		}
	}
	unknown := map[string]bool{}
	for ref, c := range b.Closings {
		if f.Matches(c) && !known[ref] {
			unknown[b.Key(ref)] = true
		}
	}
	d.Unknown = len(unknown)
	f.Refs = map[string]bool{}
	for _, id := range matched {
		ref := "close:" + id
		if filter.Refs == nil || filter.Refs[ref] {
			f.Refs[ref] = true
		}
	}
	f.Side, f.Asset, f.OptionType, f.Result = filter.Side, filter.Asset, filter.OptionType, filter.Result
	return f, d
}
func (d *Drawdown) Fill(rows []*Transaction, from string) {
	d.Lifecycle = Stats(rows).Net
	if len(rows) == 0 {
		d.Lifecycle = new(float64)
	}
	d.InWindow = new(float64)
	for _, u := range rows {
		for _, c := range u.Members {
			for _, lot := range c.Lots {
				if lot.OpenDate < from || lot.OpenDate > lot.Date || strings.TrimSpace(lot.OpenDate) == "" {
					d.OtherLots++
					continue
				}
				if net := lot.ReviewNet(); net == nil {
					d.InWindow = nil
				} else if d.InWindow != nil {
					*d.InWindow += *net
				}
			}
		}
	}
	for _, dim := range []string{"asset", "side", "optionType"} {
		d.Groups[dim] = Contributions(rows, dim)
	}
}
