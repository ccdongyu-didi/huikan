package tradeapp

import (
	"huikan/internal/ledger"
	"huikan/internal/review"
	"slices"
	"testing"
)

// Five FIFO lots, one shared opening and four distinct exit executions.
func sampleBook() ([]Fact, *review.Group) {
	var f []Fact
	for i, net := range []float64{100, 80, 120, 60, -420} {
		f = append(f, Fact{Trade: ledger.Trade{ID: string(rune('a' + i)), IBKRCloseID: []string{"1", "1", "2", "3", "4"}[i], IBKROpenID: "shared", Asset: "SPY", Side: "long", Strike: 100, OptionType: "call", Expiration: "2026-04-01", Date: "2026-03-04", OpenDate: "2026-03-01", Multiplier: 100, Quantity: 1, Entry: 6, Exit: 7, Fees: 100 - net}, Account: "A"})
	}
	return f, &review.Group{ID: "G1", Date: f[0].Date, Account: "A", Status: review.Active, Members: []string{"close:1", "close:2", "close:3"}, Rating: "A"}
}
func TestProjection(t *testing.T) {
	f, g := sampleBook()
	b, err := NewBook(f, nil)
	if err != nil || len(b.Select(Filter{})) != 4 {
		t.Fatal(err)
	}
	for _, reverse := range []bool{false, true} {
		if reverse {
			slices.Reverse(f)
		}
		b, err = NewBook(f, []*review.Group{g})
		if err != nil {
			t.Fatal(err)
		}
		items := b.Select(Filter{})
		if len(items) != 2 || len(b.Closings) != 4 {
			t.Fatal(items)
		}
		for _, u := range items {
			switch u.Key {
			case "group:G1":
				if len(u.ClosingRefs) != 3 || u.Quantity != 4 || *u.Net != 360 || !slices.Equal(b.Closings["close:1"].LotIDs, []string{"a", "b"}) {
					t.Fatal(u)
				}
			case "close:4":
				if *u.Net != -420 {
					t.Fatal(u)
				}
			default:
				t.Fatal(u)
			}
		}
	}
	slices.Reverse(f)
	f[0].IBKRCloseID = ""
	f[0].ID = "1"
	f[0].Account = ""
	b, err = NewBook(f, nil)
	if err != nil || len(b.Select(Filter{})) != 5 || b.Closings["trade:1"] == nil {
		t.Fatal(err)
	}
}
func TestProjectionScopes(t *testing.T) {
	f, g := sampleBook()
	f[3].Asset = "QQQ"
	f[3].Side = "short"
	b, e := NewBook(f, []*review.Group{g})
	if e != nil {
		t.Fatal(e)
	}
	for _, scope := range []Filter{{Refs: map[string]bool{"close:1": true, "close:2": true}}, {Asset: "SPY", Side: "long", Result: "win"}} {
		v := b.Select(scope)
		if len(v) != 1 || !v[0].Partial || v[0].Group != nil || v[0].Key != "group:G1" || *v[0].Net != 300 || len(v[0].ClosingRefs) != 2 {
			t.Fatal(v)
		}
	}
	if len(b.Select(Filter{Refs: map[string]bool{}})) != 0 || len(b.Select(Filter{Asset: "QQQ", Side: "long"})) != 0 {
		t.Fatal("scope expanded")
	}
	if b.Select(Filter{})[0].Entry != nil {
		t.Fatal("mixed contract")
	}
	for _, status := range []string{review.Dissolved, review.Suspended} {
		g.Status = status
		b, e = NewBook(f, []*review.Group{g})
		if e != nil || len(b.Select(Filter{})) != 4 {
			t.Fatal(e)
		}
	}
	g.Status = review.Active
	for _, k := range []string{"account", "date", "missing", "duplicate"} {
		facts := slices.Clone(f)
		gg := *g
		switch k {
		case "date":
			facts[2].Date = "2026-03-03"
		case "account":
			facts[2].Account = "B"
		case "missing":
			gg.Members = []string{"close:1", "close:gone"}
		case "duplicate":
			gg.Members = []string{"close:1", "close:1"}
		}
		if _, e := NewBook(facts, []*review.Group{&gg}); e == nil {
			t.Fatal(k)
		}
	}
}

func TestTradeStatisticsAndDrawdown(t *testing.T) {
	f, g := sampleBook()
	b, _ := NewBook(f, nil)
	s := Stats(b.Select(Filter{}))
	if s.Count != 4 || *s.WinRate != .75 || *s.Net != -60 {
		t.Fatal(s)
	}
	b, _ = NewBook(f, []*review.Group{g})
	rows := b.Select(Filter{})
	s = Stats(rows)
	if *s.WinRate != .5 || *s.Net != -60 || *s.Ratio != 360.0/420 || s.Pending != 1 || Calendar(rows)["2026-03"].Count != 2 {
		t.Fatal(s)
	}
	f[0].OpenDate = "2026-01-01"
	for i, n := range []float64{30, -50, -20} {
		f[i].Fees = 100 - n
	}
	b, _ = NewBook(f, []*review.Group{g})
	filter, d := b.DrawdownScope(Filter{From: "2026-02-01", To: "2026-04-01"}, []string{"1", "2"}, []string{"3"}, false)
	rows = b.Select(filter)
	d.Fill(rows, filter.From)
	if len(rows) != 1 || *d.Lifecycle != -40 || *d.InWindow != -70 || d.OtherLots != 1 || d.Unknown != 1 || d.Groups["asset"][0].Count != 1 {
		t.Fatal(d)
	}
}

func TestChartProjection(t *testing.T) {
	f, g := sampleBook()
	f[2].Quantity = 2
	f[4].Quantity = 2
	f[4].OpenDate = f[4].Date
	f[4].IBKROpenID = "reopen"
	b, _ := NewBook(f, []*review.Group{g})
	rows := b.Select(Filter{})
	days, ok := Chart(rows, "SPY", "long", "", "", "")
	if !ok || len(days) != 2 || len(days[1].Items) != 2 || days[1].Buy.Quantity != 2 || days[1].Sell.Quantity != 7 || days[1].Sell.Markers["long"].Count != 2 || days[0].Buy.Quantity != 5 {
		t.Fatal(days)
	}
	days, ok = Chart(rows, "SPY", "all", "group:G1", "2026-03-04", "")
	if !ok || len(days) != 1 || len(days[0].Items) != 1 || len(days[0].Sell.Fills) != 3 || days[0].Sell.Quantity != 5 || days[0].Buy.Quantity != 0 {
		t.Fatal(days)
	}
	if _, ok = Chart(rows, "SPY", "all", "trade:gone", "", ""); ok {
		t.Fatal("stale focus")
	}
}

func TestAutomaticGroupChartSharedOpening(t *testing.T) {
	f, g := sampleBook()
	g.Automatic, g.Members = true, []string{"close:1"}
	b, err := NewBook(f, []*review.Group{g})
	if err != nil {
		t.Fatal(err)
	}
	days, ok := Chart(b.Select(Filter{}), "SPY", "all", "", "", "")
	if !ok || len(days) != 2 || len(days[0].Items) != 4 || len(days[1].Items) != 4 {
		t.Fatal(days)
	}
	buy := days[0].Buy
	targets := buy.Markers["long"].Targets
	if len(targets) != 1 || buy.Fills[targets[0]].ChoiceQuantity != 5 || buy.Quantity != 5 || days[1].Sell.Markers["long"].Count != 4 {
		t.Fatal("shared opening must be selectable only once", buy)
	}
	focused, ok := Chart(b.Select(Filter{}), "SPY", "all", "group:G1", "", "")
	if !ok || len(focused) != 2 || focused[0].Buy.Quantity != 2 || focused[1].Sell.Quantity != 2 || focused[1].Items[0].Key != "group:G1" {
		t.Fatal("lost automatic group focus", focused)
	}
}
