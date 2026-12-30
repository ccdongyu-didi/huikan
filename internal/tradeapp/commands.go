// Package tradeapp coordinates commands spanning the ledger and trade reviews.
package tradeapp

import (
	"context"
	"database/sql"

	"huikan/internal/ledger"
	"huikan/internal/review"
)

func PatchReview(ctx context.Context, db *sql.DB, id string, change review.Change) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	closeID, err := ledger.ClosingID(ctx, tx, id)
	if err != nil {
		return err
	}
	if note := change.Note(); note != nil && closeID == "" {
		if err := ledger.SetNote(ctx, tx, id, *note); err != nil {
			return err
		}
	}
	if err := change.Apply(ctx, tx, review.ReferenceFor(id, closeID)); err != nil {
		return err
	}
	return tx.Commit()
}

func Delete(ctx context.Context, db *sql.DB, id string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	result, closeID, last, err := ledger.Delete(ctx, tx, id)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return sql.ErrNoRows
	}
	if last {
		if err := review.Clear(ctx, tx, review.ReferenceFor(id, closeID)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func Upsert(ctx context.Context, db *sql.DB, item *ledger.Trade) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := ledger.Upsert(ctx, tx, item); err != nil {
		return err
	}
	return tx.Commit()
}
