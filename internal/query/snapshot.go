package query

import (
	"context"
	"database/sql"
	"errors"

	"huikan/internal/account"
	"huikan/internal/positions"
	"huikan/internal/risk"
)

// Snapshot releases the read transaction before pricing or requesting quotes.
func (s Service) Snapshot(ctx context.Context, id, currency, target, symbol string) (risk.Stress, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return risk.Stress{}, err
	}
	defer tx.Rollback()
	day, err := positions.LatestTx(ctx, tx, id, target)
	if errors.Is(err, sql.ErrNoRows) {
		return risk.Snapshot(target, symbol, day, nil, nil), nil
	}
	if err != nil {
		return risk.Stress{}, err
	}
	facts, err := contractFacts(ctx, tx, day)
	if err != nil {
		return risk.Stress{}, err
	}
	var nav *float64
	if currency == "USD" {
		value, err := account.ReadNAVTx(ctx, tx, id, currency, day.Date)
		if err == nil {
			nav = &value
		} else if !errors.Is(err, sql.ErrNoRows) {
			return risk.Stress{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return risk.Stress{}, err
	}
	return risk.Snapshot(target, symbol, day, facts, nav), nil
}
