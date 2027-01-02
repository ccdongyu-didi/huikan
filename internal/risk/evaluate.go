package risk

import (
	"context"
	"errors"
	"time"
)

var ErrSpan = errors.New("请调整范围，最低目标价须大于零且各点可区分")

// EvaluateStress fixes the selected symbol on the first snapshot. Unlike the
// budget, stress may show partial coverage with explicit contract diagnostics.
func EvaluateStress(ctx context.Context, target, symbol string, radius float64, absolute bool, grid Grid,
	snapshot func(cutoff, symbol string) (Stress, error), quote func(symbol, date string) (Quote, error)) (Stress, error) {
	var result Stress
	for cutoff := target; ; {
		a, err := snapshot(cutoff, symbol)
		if err != nil {
			return result, err
		}
		first := cutoff == target
		if first {
			result = a
			symbol = a.Symbol
			if a.Date != "" && a.Date != target {
				result.FallbackReason = "缺少目标日持仓快照"
			}
		}
		if a.Date == "" || a.Date > cutoff || (first && len(a.Contracts) == 0) {
			break
		}
		if len(a.Contracts) > 0 {
			q, err := quote(symbol, a.Date)
			a.ApplyQuote(q)
			if a.readFailed() && err != nil {
				result.Message = err.Error()
				result.QuoteStatus = q.Status
				return result, nil
			}
			if err != nil {
				a.Message = err.Error()
			} else {
				span := radius
				if !absolute {
					span *= a.Spot
				}
				if span >= a.Spot || a.Spot-span/10 == a.Spot {
					return result, ErrSpan
				}
				if err := a.Calculate(ctx, span, grid); err != nil {
					return result, err
				}
			}
			if a.Covered > 0 {
				a.Target = target
				a.Symbols = result.Symbols
				a.FallbackReason = result.FallbackReason
				if !first {
					if a.FallbackReason != "" {
						a.FallbackReason += "，"
					}
					a.FallbackReason += result.Message
				}
				result = a
				break
			}
			if first {
				result.Message = a.Message
				result.Book = a.Book
				result.Spot = a.Spot
				result.Source = a.Source
				result.QuoteStatus = a.QuoteStatus
			}
		}
		day, err := time.Parse(time.DateOnly, a.Date)
		if err != nil {
			break
		}
		cutoff = day.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	return result, nil
}
