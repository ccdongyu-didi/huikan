// Package tradeapp coordinates commands spanning the ledger and trade reviews.
package tradeapp

import (
	"context"
	"database/sql"
	"errors"

	"huikan/internal/ledger"
	"huikan/internal/review"
)

var ErrExists = errors.New("交易记录 ID 已存在")

func (s Service) PatchReview(ctx context.Context, id, expected string, change review.Change) error {
	return s.write(ctx, func(tx *sql.Tx, space string) error {
		closeID, err := checkTarget(ctx, tx, space, id, expected)
		if err != nil {
			return err
		}
		if note := change.Note(); note != nil && closeID == "" {
			if err := ledger.SetNote(ctx, tx, id, *note); err != nil {
				return err
			}
		}
		ref := review.ReferenceFor(id, closeID)
		if err := change.Apply(ctx, tx, ref); err != nil {
			return err
		}
		if closeID != "" {
			return review.RefreshAutomaticMarks(ctx, tx, ref.Key())
		}
		return nil
	})
}

func (s Service) Delete(ctx context.Context, id, expected string) error {
	return s.write(ctx, func(tx *sql.Tx, space string) error {
		closeID, err := checkTarget(ctx, tx, space, id, expected)
		if err != nil {
			return err
		}
		ref := review.ReferenceFor(id, closeID)
		c := s.newChanges(ctx, tx)
		if err := c.capture([]string{ref.Key()}, nil); err != nil {
			return err
		}
		result, _, last, err := ledger.Delete(ctx, tx, id)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return review.ErrStale
		}
		c.batch.Record(id, ref.Key(), "")
		if last {
			c.deleted[ref.Key()] = true
			if err := review.Clear(ctx, tx, ref); err != nil {
				return err
			}
		}
		return c.finish()
	})
}

// Save separates conditional creation from editing. Upsert is only reached
// after the original row has been verified under the workspace lock.
func (s Service) Save(ctx context.Context, item *ledger.Trade, expected string, create bool) (string, error) {
	var token string
	err := s.write(ctx, func(tx *sql.Tx, space string) error {
		c := s.newChanges(ctx, tx)
		id := item.ID
		if create {
			res, err := ledger.Insert(ctx, tx, *item)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n != 1 {
				return ErrExists
			}
			c.batch.Record(id, "", "trade:"+id)
		} else {
			closeID, err := checkTarget(ctx, tx, space, id, expected)
			if err != nil {
				return err
			}
			if err := c.capture([]string{review.ReferenceFor(id, closeID).Key()}, nil); err != nil {
				return err
			}
			masked := c.batch.Masked[id]
			if err := ledger.Upsert(ctx, tx, item, masked && item.Note == ""); err != nil {
				return err
			}
			if masked && item.Note != "" {
				// This is a newly written batch note. The former manual text
				// remains in the private review history, never copied back.
				version := c.before[review.ReferenceFor(id, closeID).Key()].Versions[id]
				if err := review.ReleaseBatchMask(ctx, tx, id, version); err != nil {
					return err
				}
			}
		}
		if err := c.finish(); err != nil {
			return err
		}
		v, err := review.Revision(ctx, tx, "row:"+id)
		if err != nil {
			return err
		}
		token = review.Target(space, id, item.ClosingLot().Key(), v)
		return nil
	})
	return token, err
}
