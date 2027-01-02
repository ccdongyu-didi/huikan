// Package riskapp coordinates read-only workspace projections with market lookups.
// Market may persist completed closes, so lookups run outside query transactions.
package riskapp

import (
	"context"
	"errors"
	"math"
	"slices"
	"time"

	"huikan/internal/query"
	"huikan/internal/risk"
)

type Service struct {
	Queries query.Service
	Close   func(ctx, network context.Context, symbol, date string) (risk.Quote, error)
}

const networkBudget = 10 * time.Second

func (s Service) Stress(ctx context.Context, account, currency, target, symbol string, radius float64, absolute bool, grid risk.Grid) (risk.Stress, error) {
	network, cancel := context.WithTimeout(ctx, networkBudget)
	defer cancel()
	return risk.EvaluateStress(ctx, target, symbol, radius, absolute, grid,
		func(date, symbol string) (risk.Stress, error) {
			return s.Queries.Snapshot(ctx, account, currency, date, symbol)
		},
		func(symbol, date string) (risk.Quote, error) { return s.Close(ctx, network, symbol, date) })
}

var ErrSnapshot = errors.New("持仓读取失败")

type BudgetReport struct {
	ReadFailure *risk.QuoteStatus   `json:"readFailure,omitempty"`
	Account     string              `json:"account"`
	Target      string              `json:"target"`
	Date        string              `json:"date"`
	NAV         *float64            `json:"nav,omitempty"`
	Floor       *int64              `json:"floor,omitempty"`
	Warning     *risk.BudgetWarning `json:"warning"`
	Stress      *risk.Stress        `json:"stress,omitempty"`
	Fallback    *risk.Stress        `json:"fallback,omitempty"`
}

// Budget keeps the latest balance and target diagnostics even when only an
// older session can be fully valued. An explicit zero floor enables valuation.
func (s Service) Budget(ctx context.Context, id, target string) (BudgetReport, error) {
	b, err := s.Queries.Budget(ctx, id, target)
	if err != nil {
		return BudgetReport{}, err
	}
	out := BudgetReport{Account: id, Target: target, Date: b.Date.String, Warning: b.Warning}
	if b.NAV.Valid && !math.IsNaN(b.NAV.Float64) && !math.IsInf(b.NAV.Float64, 0) {
		out.NAV = &b.NAV.Float64
	}
	if !b.Cents.Valid {
		return out, nil
	}
	out.Floor = &b.Cents.Int64
	network, cancel := context.WithTimeout(ctx, networkBudget)
	defer cancel()
	res, err := risk.SelectBudget(target, out.Date, b.NAV.Float64,
		func() ([]string, error) { return s.Queries.BudgetDates(ctx, id, target) },
		func(date string, historical bool) (risk.Stress, error) {
			if !historical && (out.Date != target || out.NAV == nil || *out.NAV <= 0) {
				// Check for an empty book without fetching a price we can't use.
				return s.Queries.Snapshot(ctx, id, "USD", target, "SPY")
			}
			return s.budgetSnapshot(ctx, network, id, date, historical)
		})
	if err != nil {
		return out, ErrSnapshot
	}
	out.Stress, out.Fallback, out.ReadFailure = res.Current, res.Fallback, res.ReadFailure
	return out, nil
}

func (s Service) budgetSnapshot(ctx, network context.Context, id, date string, historical bool) (risk.Stress, error) {
	a, err := s.Queries.Snapshot(ctx, id, "USD", date, "SPY")
	if err != nil || a.Date != date || len(a.Contracts) == 0 {
		return a, err
	}
	// Partial valuations are useful only for target-day diagnostics.
	if historical && (len(a.Unknown) > 0 || slices.ContainsFunc(a.Contracts, func(c risk.Contract) bool { return c.Reason != "" })) {
		return a, nil
	}
	q, err := s.Close(ctx, network, "SPY", date)
	a.ApplyQuote(q)
	if err != nil {
		a.Message = err.Error()
	} else {
		a.PriceBudget()
	}
	return a, nil
}
