package account

import (
	"time"

	"huikan/internal/calendar"
)

type NAVPoint struct {
	Account  string  `json:"account"`
	Date     string  `json:"date"`
	Currency string  `json:"currency"`
	NAV      float64 `json:"nav"`
}

type CashFlowDay struct {
	Date        string
	Deposits    float64
	Withdrawals float64
}

type AdjustedPoint struct {
	NAVPoint
	Deposits    float64 `json:"deposits"`
	Withdrawals float64 `json:"withdrawals"`
	Profit      float64 `json:"profit"`
	Principal   float64 `json:"principal"`
	Baseline    string  `json:"baseline"`
}

func AdjustNAV(nav []NAVPoint, cash []CashFlowDay, periods []calendar.Range) []AdjustedPoint {
	merged := make([]calendar.Range, 0, len(periods))
	for _, period := range periods {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			end, _ := time.Parse(time.DateOnly, last.To)
			if period.From <= end.AddDate(0, 0, 1).Format(time.DateOnly) {
				last.To = max(last.To, period.To)
				continue
			}
		}
		merged = append(merged, period)
	}
	for i := len(merged) - 1; i >= 0; i-- {
		period := merged[i]
		result := make([]AdjustedPoint, 0)
		var base NAVPoint
		var deposits, withdrawals float64
		flowIndex := 0
		for _, point := range nav {
			if point.Date < period.From || point.Date > period.To {
				continue
			}
			if len(result) == 0 {
				base = point
			}
			for flowIndex < len(cash) && cash[flowIndex].Date <= point.Date {
				flow := cash[flowIndex]
				if flow.Date > base.Date {
					deposits += flow.Deposits
					withdrawals += flow.Withdrawals
				}
				flowIndex++
			}
			principal := base.NAV + deposits - withdrawals
			result = append(result, AdjustedPoint{
				NAVPoint: point, Deposits: deposits, Withdrawals: withdrawals,
				Principal: principal, Profit: point.NAV - principal, Baseline: base.Date,
			})
		}
		if len(result) >= 2 {
			return result
		}
	}
	return nil
}
