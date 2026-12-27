package risk

import (
	"math"
	"time"

	"huikan/internal/account"
	"huikan/internal/calendar"
)

type BudgetWarning struct {
	Start string  `json:"start"`
	Peak  string  `json:"peak"`
	Date  string  `json:"date"`
	Loss  float64 `json:"loss"`
	Alert bool    `json:"alert"`
}

// Flows are cumulative. Daily differences are close-of-day flows.
func BudgetDrawdown(points []account.AdjustedPoint, target string) *BudgetWarning {
	if len(points) < 2 || points[len(points)-1].Date != target {
		return nil
	}
	peak, unit := 1., 1.
	result := BudgetWarning{Start: points[0].Date, Peak: points[0].Date, Date: target}
	for i, p := range points {
		if p.NAV <= 0 || !finite(p.NAV) {
			return nil
		}
		if i == 0 {
			continue
		}
		prev := points[i-1]
		d, err := time.Parse(time.DateOnly, p.Date)
		if err != nil || prev.Date >= p.Date || prev.Date < calendar.PreviousSession(d).Format(time.DateOnly) || prev.Baseline != p.Baseline {
			return nil
		}
		flow := p.Deposits - prev.Deposits - (p.Withdrawals - prev.Withdrawals)
		unit *= (p.NAV - flow) / prev.NAV
		if !finite(unit) || unit <= 0 {
			return nil
		}
		if unit >= peak {
			peak = unit
			result.Peak = p.Date
		}
	}
	result.Loss = 1 - unit/peak
	result.Alert = unit <= peak*.8
	return &result
}

func finite(value float64) bool {
	return !math.IsNaN(value) && !math.IsInf(value, 0)
}
