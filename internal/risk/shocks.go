package risk

import (
	"math"
	"time"
)

func (a Stress) CompleteBudget() bool {
	if a.Date != a.Target || a.NAV == nil || *a.NAV <= 0 || len(a.Unknown) != 0 ||
		a.Covered == 0 || a.Covered != len(a.Contracts) || len(a.Points) != 3 {
		return false
	}
	for _, p := range a.Points {
		if p.Invalid != "" || math.Abs(p.Change*100) >= 1<<53 {
			return false
		}
	}
	return true
}

// Keep only the three fixed shocks. Changes are unrounded signed contract
// contributions, so the sizing editor can scale them without repricing.
func (a *Stress) PriceBudget() {
	target := a.Spot * .9
	start, _ := time.Parse(time.DateOnly, a.Date)
	for _, days := range []int{0, 30, 90} {
		a.Columns = append(a.Columns, Column{Days: days, Date: start.AddDate(0, 0, days).Format(time.DateOnly)})
		a.Points = append(a.Points, Point{Spot: target})
	}
	for i := range a.Contracts {
		c := &a.Contracts[i]
		if c.Reason != "" {
			continue
		}
		m, err := c.calibrate(a.Date, a.Spot)
		if err != nil {
			c.Reason = err.Error()
			continue
		}
		a.Covered++
		c.Changes = make([]float64, len(a.Columns))
		for j, col := range a.Columns {
			var delta float64
			if col.Days == 0 {
				delta = math.Max(-*c.Mark, m.option.Price(target, m.iv)-m.baseline)
			} else {
				delta = m.value(a.Spot, target, col.Days, "linear") - *c.Mark
			}
			change := delta * c.Quantity * c.Multiplier
			p := &a.Points[j]
			if !finite(change) || delta < -*c.Mark || !finite(p.Change+change) {
				p.Invalid = "该期限无法可靠估值"
				continue
			}
			c.Changes[j] = change
			p.Change += change
		}
	}
}

type BudgetScenarios struct {
	Current, Fallback *Stress
	ReadFailure       *QuoteStatus
}

// SelectBudget keeps partial current-day diagnostics apart from a complete
// historical valuation. Only query older dates if necessary.
func SelectBudget(target, latest string, nav float64, candidates func() ([]string, error), snapshot func(string, bool) (Stress, error)) (BudgetScenarios, error) {
	var result BudgetScenarios
	// The latest position report can arrive independently of NAV. A confirmed
	// empty book stops fallback even if the two report dates differ.
	a, err := snapshot(target, false)
	if err != nil {
		return result, err
	}
	if a.Date != "" && len(a.Contracts) == 0 && len(a.Unknown) == 0 {
		result.Current = &a
		return result, nil
	}
	if latest == target && finite(nav) && nav > 0 {
		result.Current = &a
		if a.readFailed() || (a.CompleteBudget() && *a.NAV == nav) {
			return result, nil
		}
	}
	dates, err := candidates()
	if err != nil {
		return result, err
	}
	for _, date := range dates {
		a, err := snapshot(date, true)
		if err != nil {
			return result, err
		}
		if a.readFailed() {
			result.ReadFailure = a.QuoteStatus
			break
		}
		if a.CompleteBudget() {
			result.Fallback = &a
			break
		}
	}
	return result, nil
}
