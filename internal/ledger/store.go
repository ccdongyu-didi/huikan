package ledger

import (
	"context"
	"database/sql"
)

func Insert(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, item Trade) (sql.Result, error) {
	entry := item.Entry
	if item.IBKRRealized != nil {
		// The legacy schema requires a positive entry. Reads omit it for broker-P/L records.
		entry = 1
	}
	return db.ExecContext(ctx, `
		INSERT INTO trades (id, asset, market, option_type, side, trade_date, strike, expiration,
			entry, `+"`exit`"+`, quantity, multiplier, fees, fee_rebate, note, ibkr_realized, open_date, ibkr_close_id, opened_at, ibkr_open_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON DUPLICATE KEY UPDATE id=id`,
		item.ID, item.Asset, item.Market, item.OptionType, item.Side, item.Date,
		item.Strike, item.Expiration, entry, item.Exit, item.Quantity,
		item.Multiplier, max(0, item.Fees), max(0, -item.Fees), item.Note, item.IBKRRealized, item.OpenDate, item.IBKRCloseID, item.OpenedAt, item.IBKROpenID,
	)
}

func Upsert(ctx context.Context, tx *sql.Tx, item *Trade, preserveNote bool) error {
	id := item.ID
	var oldDate string
	if _, err := Insert(ctx, tx, *item); err != nil {
		return err
	}
	if err := tx.QueryRowContext(ctx, "SELECT ibkr_close_id, opened_at, ibkr_open_id, open_date FROM trades WHERE id=? AND ibkr_realized IS NULL", id).Scan(&item.IBKRCloseID, &item.OpenedAt, &item.IBKROpenID, &oldDate); err != nil {
		return err
	}
	if oldDate != item.OpenDate {
		item.OpenedAt = ""
		item.IBKROpenID = ""
	}
	_, err := tx.ExecContext(ctx, `UPDATE trades SET asset=?,market=?,option_type=?,side=?,trade_date=?,strike=?,expiration=?,
 entry=?,`+"`exit`"+`=?,quantity=?,multiplier=?,fees=?,fee_rebate=?,note=CASE WHEN ? THEN note ELSE ? END,open_date=?,opened_at=?,ibkr_open_id=? WHERE id=?`,
		item.Asset, item.Market, item.OptionType, item.Side, item.Date, item.Strike, item.Expiration,
		item.Entry, item.Exit, item.Quantity, item.Multiplier, max(0, item.Fees), max(0, -item.Fees),
		preserveNote, item.Note, item.OpenDate, item.OpenedAt, item.IBKROpenID, id)
	return err
}

// SetNote changes only the manual trade's note. Broker lots retain their own
// original notes independently of the review for the whole closing.
func SetNote(ctx context.Context, tx *sql.Tx, id, note string) error {
	_, err := tx.ExecContext(ctx, "UPDATE trades SET note=? WHERE id=? AND ibkr_close_id=''", note, id)
	return err
}

func ClosingID(ctx context.Context, tx *sql.Tx, id string) (string, error) {
	var closeID string
	err := tx.QueryRowContext(ctx, "SELECT ibkr_close_id FROM trades WHERE id=?", id).Scan(&closeID)
	return closeID, err
}

// Delete returns whether the caller must also clear the review for this reference.
func Delete(ctx context.Context, tx *sql.Tx, id string) (sql.Result, string, bool, error) {
	closeID, err := ClosingID(ctx, tx, id)
	if err != nil {
		return nil, "", false, err
	}
	result, err := tx.ExecContext(ctx, "DELETE FROM trades WHERE id = ?", id)
	if err != nil || closeID == "" {
		return result, closeID, err == nil, err
	}
	var remaining bool
	err = tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM trades WHERE ibkr_close_id=?)", closeID).Scan(&remaining)
	return result, closeID, !remaining, err
}

// InsertCloseAccount requires a new row. Initialization must fail on existing data.
func InsertCloseAccount(ctx context.Context, tx *sql.Tx, id, account string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO ibkr_close_accounts(close_id,account) VALUES(?,?)", id, account)
	return err
}

func ClearGuestSample(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM trades WHERE id LIKE 'sample-%' AND ibkr_close_id=id"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM ibkr_close_accounts WHERE account='DEMO' AND close_id LIKE 'sample-%'")
	return err
}
