package risk

import (
	"context"
	"math"
	"slices"
	"time"
)

type Grid struct {
	Days int
	Path string
}
type Column struct {
	Balance  []BalanceBand `json:"balance,omitempty"`
	Days     int           `json:"days"`
	Date     string        `json:"date"`
	Expiring float64       `json:"expiring,omitempty"`
}

var heatSchedule = map[int][]int{
	30:  {0, 1, 3, 5, 7, 10, 14, 21, 30},
	90:  {0, 1, 3, 7, 14, 21, 30, 45, 60, 90},
	180: {0, 1, 7, 14, 30, 45, 60, 90, 120, 150, 180},
	365: {0, 7, 14, 30, 60, 90, 120, 180, 240, 300, 365},
}

func (c Contract) group() string {
	side, right := "Long", "Call"
	if c.Quantity < 0 {
		side = "Short"
	}
	if c.Right == "P" {
		right = "Put"
	}
	return side + " " + right
}

func (a *Stress) timeline(days int) []Column {
	origin, _ := time.Parse(time.DateOnly, a.Date)
	counts := map[int]float64{}
	for _, d := range heatSchedule[days] {
		counts[d] = 0
	}
	for _, c := range a.Contracts {
		if c.Reason != "" {
			continue
		}
		end, _ := time.Parse(time.DateOnly, c.Expiry)
		d := int(end.Sub(origin).Hours() / 24)
		if d >= 0 && d <= days {
			counts[d] += math.Abs(c.Quantity)
		}
	}
	cols := make([]Column, 0, len(counts))
	for d, n := range counts {
		cols = append(cols, Column{Days: d, Date: origin.AddDate(0, 0, d).Format(time.DateOnly), Expiring: n})
	}
	slices.SortFunc(cols, func(a, b Column) int { return a.Days - b.Days })
	return cols
}

// Each cell is an independent path ending at target on day t.
// Once expired, only the payoff at the path's expiry spot remains.
func (m stressModel) value(spot, target float64, t int, path string) float64 {
	if t >= m.expiryDays && path == "linear" {
		target = spot + (target-spot)*float64(m.expiryDays)/float64(t)
	}
	m.option.Years = float64(max(0, m.expiryDays-t)) / 365
	return m.option.Price(target, m.iv)
}

// Keep the existing 21 curve points as the first column. The same flat
// index addresses portfolio, contract prices and contributions.
func (a *Stress) project(ctx context.Context, models []stressModel, h Grid) error {
	a.Columns = a.timeline(h.Days)
	today := a.Points
	for _, col := range a.Columns[1:] {
		for _, row := range today {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := Point{Spot: row.Spot, Groups: map[string]float64{"Long Call": 0, "Short Call": 0, "Long Put": 0, "Short Put": 0}}
			for i := range a.Contracts {
				c := &a.Contracts[i]
				if c.Reason != "" {
					continue
				}
				price := models[i].value(a.Spot, row.Spot, col.Days, h.Path)
				change := (price - *c.Mark) * c.Quantity * c.Multiplier
				if !finite(price) || price < 0 || !finite(change) {
					p.Invalid = "该情景无法可靠估值"
					price, change = 0, 0
				}
				c.Prices = append(c.Prices, price)
				c.Changes = append(c.Changes, change)
				p.Change += change
				p.Groups[c.group()] += change
				if col.Days >= models[i].expiryDays {
					p.Settled += price * c.Quantity * c.Multiplier
				}
			}
			p.Total = a.Base + p.Change
			a.Points = append(a.Points, p)
		}
	}
	for i := range a.Columns {
		a.Columns[i].Balance = balanceBands(a.Points[i*len(today) : (i+1)*len(today)])
	}
	return nil
}

// A single price is represented by a band of zero width. Do not
// interpolate over missing values, or count the ends of a plateau twice.
type BalanceBand struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

func balanceBands(points []Point) []BalanceBand {
	var bands []BalanceBand
	for i := 0; i < len(points); i++ {
		p := points[i]
		if p.Invalid != "" {
			continue
		}
		if p.Change == 0 {
			lo := p.Spot
			for i+1 < len(points) && points[i+1].Invalid == "" && points[i+1].Change == 0 {
				i++
			}
			bands = append(bands, BalanceBand{lo, points[i].Spot})
			continue
		}
		if i == 0 {
			continue
		}
		prev := points[i-1]
		if prev.Invalid != "" || prev.Change == 0 || (prev.Change < 0) == (p.Change < 0) {
			continue
		}
		spot := prev.Spot - prev.Change*(p.Spot-prev.Spot)/(p.Change-prev.Change)
		bands = append(bands, BalanceBand{spot, spot})
	}
	return bands
}
func ValidHorizon(days int) bool { return heatSchedule[days] != nil }
