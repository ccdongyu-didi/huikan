package tradeapp

import (
	"huikan/internal/ledger"
	"sort"
	"strings"
)

// A chart fill references one representative lot for the chain anchor.
// Quantity and premium cover precisely this transaction's matched shares.
type Fill struct {
	ID             string  `json:"id"`
	Key            string  `json:"key"`
	Event          string  `json:"event"`
	Open           bool    `json:"isOpen"`
	Price          float64 `json:"price"`
	Quantity       float64 `json:"quantity"`
	ChoiceQuantity float64 `json:"choiceQuantity"`
	Premium        float64 `json:"premium"`
}
type Marker struct {
	Quantity float64 `json:"quantity"`
	Targets  []int   `json:"targets"`
	Count    int     `json:"count"`
}
type ChartSide struct {
	Fills    []*Fill            `json:"fills"`
	Quantity float64            `json:"quantity"`
	Markers  map[string]*Marker `json:"markers"`
	events   map[[2]string]int
	choices  map[[2]string]*Fill
}
type ChartItem struct {
	Key  string `json:"key"`
	Buy  []int  `json:"buy"`
	Sell []int  `json:"sell"`
}
type ChartDay struct {
	Date  string       `json:"date"`
	Net   float64      `json:"net"`
	Buy   *ChartSide   `json:"buy"`
	Sell  *ChartSide   `json:"sell"`
	Items []*ChartItem `json:"items"`
	items map[string]*ChartItem
}

func newChartSide() *ChartSide {
	return &ChartSide{Fills: []*Fill{}, Markers: map[string]*Marker{"long": {}, "short": {}}, events: map[[2]string]int{}, choices: map[[2]string]*Fill{}}
}
func Chart(rows []*Transaction, symbol, position, focus, from, to string, omit ...string) ([]*ChartDay, bool) {
	days := []*ChartDay{}
	index := map[string]*ChartDay{}
	hidden := map[string]bool{}
	for _, id := range omit {
		hidden[id] = true
	}
	found := focus == ""
	add := func(key string, t ledger.Trade, open, manualGroup bool) {
		date, event, price := t.Date, t.ClosingLot().Key(), t.Exit
		if open {
			date, event, price = t.OpenDate, t.OpeningKey(), t.Entry
		}
		if event == "" || date < from || to != "" && date > to || hidden[event] {
			return
		}
		day := index[date]
		if day == nil {
			day = &ChartDay{Date: date, Buy: newChartSide(), Sell: newChartSide(), items: map[string]*ChartItem{}}
			index[date] = day
			days = append(days, day)
		}
		item := day.items[key]
		if item == nil {
			item = &ChartItem{Key: key}
			day.items[key] = item
			day.Items = append(day.Items, item)
		}
		side, refs, sign := day.Sell, &item.Sell, 1.0
		if (t.Side == "long") == open {
			side, refs, sign = day.Buy, &item.Buy, -1
		}
		identity := [2]string{key, event}
		n, exists := side.events[identity]
		if !exists {
			n = len(side.Fills)
			side.events[identity] = n
			side.Fills = append(side.Fills, &Fill{ID: t.ID, Key: key, Event: event, Open: open, Price: price})
			*refs = append(*refs, n)
		}
		fill := side.Fills[n]
		if t.ID < fill.ID {
			fill.ID = t.ID
		}
		premium := price * t.Quantity * t.Multiplier
		fill.Quantity += t.Quantity
		fill.Premium += premium
		side.Quantity += t.Quantity
		day.Net += sign * premium
		marker := side.Markers[t.Side]
		marker.Quantity += t.Quantity
		target := event
		// The single-exit chain is anchored to an execution. An opening
		// shared by an automatic group and another exit is one choice.
		if manualGroup {
			target = key
		}
		choice := [2]string{target, t.Side}
		if side.choices[choice] == nil {
			side.choices[choice] = fill
			marker.Targets = append(marker.Targets, n)
			marker.Count++
		}
		side.choices[choice].ChoiceQuantity += t.Quantity
	}
	for _, u := range rows {
		for _, c := range u.Members {
			key := u.Key
			if focus != "" && key != focus {
				if c.Ref != focus {
					continue
				}
				key = focus
			}
			found = true
			if !strings.EqualFold(c.Asset, symbol) || position != "" && position != "all" && position != c.Side {
				continue
			}
			manualGroup := key == u.Key && u.Group != nil && !u.Group.Automatic
			for _, t := range c.Lots {
				if t.ReviewNet() == nil || t.Side != "long" && t.Side != "short" {
					continue
				}
				add(key, t, true, manualGroup)
				add(key, t, false, manualGroup)
			}
		}
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date < days[j].Date })
	return days, found
}
