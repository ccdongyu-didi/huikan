package workbench

import (
	"context"
	"errors"
	"math"
	"net/url"
	"slices"
	"strconv"
	"time"
)

type heatRequest struct {
	days int
	path string
}
type stressColumn struct {
	Balance  []balanceBand `json:"balance,omitempty"`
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

func parseHeatRequest(q url.Values, radius *float64) (heatRequest, error) {
	if !q.Has("view") && !q.Has("days") && !q.Has("path") {
		return heatRequest{}, nil
	}
	h := heatRequest{180, "linear"}
	if q.Has("days") {
		h.days, _ = strconv.Atoi(q.Get("days"))
	}
	if q.Has("path") {
		h.path = q.Get("path")
	}
	if !q.Has("range") {
		*radius = .2
	}
	if len(q["view"]) != 1 || q.Get("view") != "heatmap" || q.Has("amount") ||
		len(q["days"]) > 1 || len(q["path"]) > 1 || heatSchedule[h.days] == nil ||
		(h.path != "linear" && h.path != "instant") ||
		!slices.Contains([]float64{.05, .1, .2, .3}, *radius) {
		return heatRequest{}, errors.New("请选择有效的热力图范围、时间与价格路径")
	}
	return h, nil
}

func (c stressContract) group() string {
	side, right := "Long", "Call"
	if c.Quantity < 0 {
		side = "Short"
	}
	if c.Right == "P" {
		right = "Put"
	}
	return side + " " + right
}

func (a *accountStress) timeline(days int) []stressColumn {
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
	cols := make([]stressColumn, 0, len(counts))
	for d, n := range counts {
		cols = append(cols, stressColumn{Days: d, Date: origin.AddDate(0, 0, d).Format(time.DateOnly), Expiring: n})
	}
	slices.SortFunc(cols, func(a, b stressColumn) int { return a.Days - b.Days })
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
func (a *accountStress) project(ctx context.Context, models []stressModel, h heatRequest) error {
	a.Columns = a.timeline(h.days)
	today := a.Points
	for _, col := range a.Columns[1:] {
		for _, row := range today {
			if err := ctx.Err(); err != nil {
				return err
			}
			p := stressPoint{Spot: row.Spot, Groups: map[string]float64{"Long Call": 0, "Short Call": 0, "Long Put": 0, "Short Put": 0}}
			for i := range a.Contracts {
				c := &a.Contracts[i]
				if c.Reason != "" {
					continue
				}
				price := models[i].value(a.Spot, row.Spot, col.Days, h.path)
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
type balanceBand struct {
	Low  float64 `json:"low"`
	High float64 `json:"high"`
}

func balanceBands(points []stressPoint) []balanceBand {
	var bands []balanceBand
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
			bands = append(bands, balanceBand{lo, points[i].Spot})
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
		bands = append(bands, balanceBand{spot, spot})
	}
	return bands
}
