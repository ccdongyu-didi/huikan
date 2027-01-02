package query

import (
	"context"
	"database/sql"
	"sort"
	"strings"

	"huikan/internal/ledger"
)

// ReviewClosings first discovers keys by day or changed row, then fetches
// all surviving lots for those keys regardless of date, option fields or page.
func ReviewClosings(ctx context.Context, tx *sql.Tx, date string, refs, changedRows []string) (map[string]*ledger.ReviewClosing, error) {
	keys := map[string]bool{}
	for _, ref := range refs {
		if ref != "" {
			keys[ref] = true
		}
	}
	if date != "" {
		rows, err := tx.QueryContext(ctx, "SELECT id,ibkr_close_id FROM trades WHERE trade_date=?", date)
		if err != nil {
			return nil, err
		}
		if err = collectRefs(rows, keys); err != nil {
			return nil, err
		}
	}
	for len(changedRows) > 0 {
		n := min(256, len(changedRows))
		rows, err := tx.QueryContext(ctx, "SELECT id,ibkr_close_id FROM trades WHERE id IN "+placeholders(n), argsFor(changedRows[:n])...)
		if err != nil {
			return nil, err
		}
		if err = collectRefs(rows, keys); err != nil {
			return nil, err
		}
		changedRows = changedRows[n:]
	}
	var manual, broker []string
	for key := range keys {
		if id, ok := strings.CutPrefix(key, "close:"); ok && id != "" {
			broker = append(broker, id)
		} else if id, ok := strings.CutPrefix(key, "trade:"); ok && id != "" {
			manual = append(manual, id)
		}
	}
	out := map[string]*ledger.ReviewClosing{}
	for i, ids := range [][]string{manual, broker} {
		sort.Strings(ids)
		for len(ids) > 0 {
			n := min(len(ids), 256)
			if err := readReviewLots(ctx, tx, ids[:n], i == 1, out); err != nil {
				return nil, err
			}
			ids = ids[n:]
		}
	}
	return out, nil
}

func placeholders(n int) string { return "(?" + strings.Repeat(",?", n-1) + ")" }
func argsFor(ids []string) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

func collectRefs(rows *sql.Rows, keys map[string]bool) error {
	defer rows.Close()
	for rows.Next() {
		var lot ledger.Lot
		if err := rows.Scan(&lot.ID, &lot.CloseID); err != nil {
			return err
		}
		keys[lot.Key()] = true
	}
	return rows.Err()
}

func readReviewLots(ctx context.Context, tx *sql.Tx, ids []string, broker bool, index map[string]*ledger.ReviewClosing) error {
	const fields = `SELECT t.id,t.ibkr_close_id,t.trade_date,t.asset,t.option_type,t.side,t.strike,t.expiration,t.multiplier,
 t.open_date,t.opened_at,t.ibkr_open_id,CASE WHEN t.ibkr_realized IS NULL THEN t.entry ELSE 0 END,t.` + "`exit`" + `,t.quantity,
 t.fees-t.fee_rebate,t.ibkr_realized,t.note,COALESCE(ac.account,''),COALESCE(v.revision,0),
 EXISTS(SELECT 1 FROM review_group_pending p WHERE p.masked_row=t.id AND p.masked_version=COALESCE(v.revision,0))
 FROM trades t LEFT JOIN ibkr_close_accounts ac ON ac.close_id=t.ibkr_close_id AND t.ibkr_close_id<>''
 LEFT JOIN review_group_state v ON v.scope_key=CONCAT('row:',t.id) WHERE `
	key := "t.ibkr_close_id='' AND t.id IN "
	if broker {
		key = "t.ibkr_close_id IN "
	}
	rows, err := tx.QueryContext(ctx, fields+key+placeholders(len(ids))+" ORDER BY t.id", argsFor(ids)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var t ledger.Trade
		var account string
		var version int64
		var masked bool
		if err := rows.Scan(&t.ID, &t.IBKRCloseID, &t.Date, &t.Asset, &t.OptionType, &t.Side, &t.Strike, &t.Expiration, &t.Multiplier,
			&t.OpenDate, &t.OpenedAt, &t.IBKROpenID, &t.Entry, &t.Exit, &t.Quantity, &t.Fees, &t.IBKRRealized, &t.Note, &account, &version, &masked); err != nil {
			return err
		}
		if masked {
			t.Note = ""
		}
		ledger.AppendReviewLot(index, t, account)
		c := index[t.ClosingLot().Key()]
		if c.Versions == nil {
			c.Versions = map[string]int64{}
			c.Masked = map[string]bool{}
		}
		c.Versions[t.ID], c.Masked[t.ID] = version, masked
	}
	return rows.Err()
}

// OriginalReviews fetches the single-closing marks in one day-scoped read.
// Do not reuse the option-completeness filter from statistics. Manual and
// batch notes are already on the (masked) lots read in this transaction.
func OriginalReviews(ctx context.Context, tx *sql.Tx, date string) (map[string]RatedTrade, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.id,t.ibkr_close_id,COALESCE(r.rating,''),COALESCE(g.tags_json,'[]'),n.review_note
 FROM trades t LEFT JOIN trade_ratings r ON r.is_closing=(t.ibkr_close_id<>'')
 AND r.ref_id=CASE WHEN t.ibkr_close_id='' THEN t.id ELSE t.ibkr_close_id END
 LEFT JOIN trade_tags g ON g.is_closing=(t.ibkr_close_id<>'')
 AND g.ref_id=CASE WHEN t.ibkr_close_id='' THEN t.id ELSE t.ibkr_close_id END
 LEFT JOIN closing_notes n ON n.ref_id=t.ibkr_close_id AND t.ibkr_close_id<>''
 WHERE t.trade_date=?`, date)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]RatedTrade{}
	for rows.Next() {
		var item RatedTrade
		var tags []byte
		if err := rows.Scan(&item.ID, &item.IBKRCloseID, &item.Rating, &tags, &item.ReviewNote); err != nil {
			return nil, err
		}
		item.Tags = tags
		out[item.ClosingLot().Key()] = item
	}
	return out, rows.Err()
}

// UngroupedExits finds multi-lot candidates on upgrade and archive corrections.
// Exclude existing owners so they do not trigger per-exit reads.
func UngroupedExits(ctx context.Context, tx *sql.Tx) ([]string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT t.ibkr_close_id FROM trades t
 JOIN ibkr_close_accounts a ON a.close_id=t.ibkr_close_id
 LEFT JOIN review_group_members m ON m.is_closing=1 AND m.ref_id=t.ibkr_close_id
 WHERE t.ibkr_close_id<>'' AND m.group_id IS NULL
 GROUP BY t.ibkr_close_id HAVING COUNT(*)>1 ORDER BY t.ibkr_close_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var refs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		refs = append(refs, "close:"+id)
	}
	return refs, rows.Err()
}
