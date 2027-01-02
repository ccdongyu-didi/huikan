package ingestion

import (
	"context"
	"database/sql"
	"slices"
	"time"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
)

type scheduledBatch struct {
	proof reportProof
	write func(context.Context, *sql.Tx, *TradeChanges) error
}

// The fetch/parse phase has no write side effects. In particular a settlement
// in a statement without OpenPositions must pass the same authority check.
func scheduledReport(kind string, scope reportProof, snap flexSnapshot, dates calendar.Range, history bool, xml []byte) (scheduledBatch, error) {
	var b scheduledBatch
	switch kind {
	case "positions":
		// An early daily statement can still contain yesterday's actual snapshot.
		// Compensation has an exact date and never accepts a fallback.
		accepted := dates
		if !history {
			day, _ := time.Parse(time.DateOnly, dates.To)
			accepted.From = calendar.PreviousSession(day).Format(time.DateOnly)
		}
		snapshots, events, err := ParsePositionReport(xml, accepted, dates.To)
		if err != nil {
			return b, err
		}
		b.proof = positionProof(positionBatch{snapshots: snapshots, events: events})
		for _, snapshot := range snapshots {
			if snapshot.Date != accepted.From && snapshot.Date != accepted.To {
				return b, ErrFlexUnavailable
			}
		}
		for _, event := range events {
			if event.Date != accepted.From && event.Date != accepted.To {
				return b, errFlexScope
			}
		}
		b.write = func(ctx context.Context, tx *sql.Tx, changes *TradeChanges) error {
			return writePositionReport(ctx, tx, snapshots, events)
		}
	case "nav":
		rows, _, err := ParseIBKRNAV(xml, dates, snap.currency(kind))
		if err != nil {
			return b, err
		}
		b.proof = navProof(rows)
		b.write = func(ctx context.Context, tx *sql.Tx, changes *TradeChanges) error {
			return accounts.WriteNAV(ctx, tx, rows)
		}
	case "cash":
		periods, err := ParseIBKRCashFlow(xml, dates, snap.currency(kind))
		if err != nil {
			return b, err
		}
		for _, r := range periods {
			if r.Range.From > dates.From {
				return b, ErrFlexUnavailable
			}
		}
		b.proof = cashProof(periods)
		b.write = func(ctx context.Context, tx *sql.Tx, changes *TradeChanges) error {
			_, err := accounts.WriteCashFlow(ctx, tx, periods)
			return err
		}
	case "trades":
		fills, ids, skipped, err := ParseTradeBackfillBatch(xml, dates)
		if err != nil {
			return b, err
		}
		b.proof = tradeProof(ids, dates)
		b.write = func(ctx context.Context, tx *sql.Tx, changes *TradeChanges) error {
			return applyOnlineTrades(ctx, tx, snap, dates, ids, fills, &ImportResult{Skipped: skipped}, changes)
		}
	default:
		return b, errFlexScope
	}
	if !slices.Equal(scope.Subjects, b.proof.Subjects) {
		return scheduledBatch{}, errFlexScope
	}
	return b, nil
}
