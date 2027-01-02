package risk

import (
	"context"
	"errors"
	"math"
	"time"

	"huikan/internal/optionpricing"
)

const (
	ScenarioRate  = .04
	ScenarioYield = .01
)

type Point struct {
	Spot    float64            `json:"spot"`
	Change  float64            `json:"change"`
	Total   float64            `json:"total"`
	Invalid string             `json:"invalid,omitempty"`
	Settled float64            `json:"settled,omitempty"`
	Groups  map[string]float64 `json:"groups"`
}

type QuoteStatus struct {
	Date        string `json:"date"`
	Stale       bool   `json:"stale"`
	Reason      string `json:"reason,omitempty"`
	Persistence string `json:"persistence,omitempty"`
}

type Quote struct {
	Price  float64
	Source string
	Status *QuoteStatus
}

func (a *Stress) ApplyQuote(q Quote) {
	a.Spot, a.Source, a.QuoteStatus = q.Price, q.Source, q.Status
}

func (a Stress) readFailed() bool {
	return a.QuoteStatus != nil && a.QuoteStatus.Reason == "read_failed"
}

type Stress struct {
	QuoteStatus *QuoteStatus `json:"quoteStatus,omitempty"`
	Book
	FallbackReason string   `json:"fallbackReason,omitempty"`
	Target         string   `json:"target"`
	Date           string   `json:"date"`
	Spot           float64  `json:"spot,omitempty"`
	Source         string   `json:"source,omitempty"`
	NAV            *float64 `json:"nav,omitempty"`
	Covered        int      `json:"covered"`
	Base           float64  `json:"base"`
	Columns        []Column `json:"columns,omitempty"`
	Points         []Point  `json:"points"`
	Message        string   `json:"message,omitempty"`
}

type stressModel struct {
	option       optionpricing.Option
	iv, baseline float64
	expiryDays   int
}

func (c *Contract) calibrate(date string, spot float64) (stressModel, error) {
	if c.Mark == nil {
		return stressModel{}, errors.New("缺少日终报价")
	}
	expiry, _ := time.Parse(time.DateOnly, c.Expiry)
	day, _ := time.Parse(time.DateOnly, date)
	option := optionpricing.Option{
		Put: c.Right == "P", American: optionpricing.DefaultStyle(c.Symbol) == "american", Strike: c.Strike,
		Years: expiry.Sub(day).Hours() / (24 * 365),
		Rate:  ScenarioRate, DividendYield: ScenarioYield,
	}
	mark := *c.Mark
	iv, err := option.ImpliedVolatility(spot, mark)
	if err != nil {
		return stressModel{}, err
	}
	baseline := option.Price(spot, iv)
	if iv <= 0 || !finite(baseline) || math.Abs(baseline-mark) > .005 {
		return stressModel{}, errors.New("无法可靠反推隐含波动率")
	}
	return stressModel{option, iv, baseline, int(expiry.Sub(day).Hours() / 24)}, nil
}

func (c *Contract) reprice(model stressModel, points []Point) error {
	mark := *c.Mark
	prices := make([]float64, len(points))
	changes := make([]float64, len(points))
	for i, p := range points {
		delta := model.option.Price(p.Spot, model.iv) - model.baseline
		prices[i] = mark + delta
		if !finite(prices[i]) || prices[i] < -.005 {
			return errors.New("情景价格无效")
		}
		prices[i] = max(0, prices[i])
		changes[i] = (prices[i] - mark) * c.Quantity * c.Multiplier
		if !finite(changes[i]) {
			return errors.New("情景金额无效")
		}
	}
	c.Prices, c.Changes = prices, changes
	return nil
}

func (a *Stress) Calculate(ctx context.Context, span float64, grid Grid) error {
	const halfSteps = 10
	for i := -halfSteps; i <= halfSteps; i++ {
		a.Points = append(a.Points, Point{Spot: a.Spot + span*float64(i)/halfSteps, Groups: map[string]float64{"Long Call": 0, "Short Call": 0, "Long Put": 0, "Short Put": 0}})
	}
	models := make([]stressModel, len(a.Contracts))
	for i := range a.Contracts {
		if err := ctx.Err(); err != nil {
			return err
		}
		c := &a.Contracts[i]
		if c.Reason != "" {
			continue
		}
		model, err := c.calibrate(a.Date, a.Spot)
		if err == nil {
			err = c.reprice(model, a.Points)
		}
		if err != nil {
			c.Reason = err.Error()
			continue
		}
		models[i] = model
		v := model.option.Valuation(a.Spot, model.iv)
		// Fixed shocks remain comparable even when the displayed range is narrower.
		shock := func(factor float64) float64 {
			return max(-*c.Mark, model.option.Price(a.Spot*factor, model.iv)-model.baseline)
		}
		u := Unit{Delta: v.Delta, Theta: v.Theta, Down: shock(.9), Up: shock(1.1)}
		if finite(u.Delta) && finite(u.Theta) && finite(u.Down) && finite(u.Up) {
			c.Unit = &u
		}
		a.Covered++
		a.Base += *c.Mark * c.Quantity * c.Multiplier
		for j, change := range c.Changes {
			a.Points[j].Change += change
			a.Points[j].Groups[c.group()] += change
		}
	}
	if a.Covered == 0 {
		a.Points = nil
		a.Message = a.Date + " 已识别的期权均无法估值，请核对合约明细"
		if len(a.Contracts) > 0 && a.Contracts[0].Reason != "" {
			a.Message += "（" + a.Contracts[0].Reason + "）"
		}
	}
	for i := range a.Points {
		a.Points[i].Total = a.Base + a.Points[i].Change
	}
	if grid.Days > 0 && a.Covered > 0 {
		return a.project(ctx, models, grid)
	}
	return nil
}

// Valuation returns the calibrated sensitivities at the snapshot price.
func (c *Contract) Valuation(date string, spot float64) (optionpricing.CallValuation, error) {
	m, err := c.calibrate(date, spot)
	if err != nil {
		return optionpricing.CallValuation{}, err
	}
	return m.option.Valuation(spot, m.iv), nil
}
