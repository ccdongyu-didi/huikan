package ledger

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

var ErrConflictingMatch = errors.New("平仓成交与上次导入的配对结果不同，请使用包含相同开仓历史的报表")

type Conflict struct {
	Asset    string  `json:"asset"`
	Date     string  `json:"date"`
	Quantity float64 `json:"quantity"`
}

type ImportResult struct {
	WrittenClosings []string   `json:"writtenClosings,omitempty"`
	Conflicts       []Conflict `json:"conflicts,omitempty"`
	Realized        int        `json:"realized"`
	Upgraded        int        `json:"upgraded"`
	Pending         []Pending  `json:"pending"`
	Imported        int        `json:"imported"`
	Duplicates      int        `json:"duplicates"`
	Skipped         int        `json:"skipped"`
	OpenContracts   float64    `json:"openContracts"`
}

// WriteMatches participates in the caller's import transaction. Automated
// sync keeps conflicting groups intact, while uploads reject the entire batch.
func WriteMatches(ctx context.Context, tx *sql.Tx, items []Match, result *ImportResult, automatic bool, changes *ImportChanges) error {
	if err := changes.Before(items); err != nil {
		return err
	}
	for start := 0; start < len(items); {
		end := start + 1
		closeID := items[start].CloseID
		for end < len(items) && items[end].CloseID == closeID {
			end++
		}
		group := items[start:end]
		fallback := group[0].IBKRRealized != nil
		fingerprint := "realized"
		if !fallback {
			// Keep prior fingerprints compatible when reimporting to fill opening dates.
			pairs := append([]Match(nil), group...)
			for i := range pairs {
				pairs[i].OpenDate = ""
				pairs[i].OpenedAt = ""
				pairs[i].IBKROpenID = ""
			}
			data, err := json.Marshal(pairs)
			if err != nil {
				return err
			}
			fingerprint = fmt.Sprintf("%x", sha256.Sum256(data))
		}
		_, err := tx.ExecContext(ctx, "INSERT INTO ibkr_closings VALUES (?, ?) ON DUPLICATE KEY UPDATE id=id", closeID, fingerprint)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_close_accounts (close_id, account)
			VALUES (?, ?) ON DUPLICATE KEY UPDATE close_id=close_id`, closeID, group[0].Account); err != nil {
			return err
		}
		var stored string
		if err := tx.QueryRowContext(ctx, "SELECT fingerprint FROM ibkr_closings WHERE id = ?", closeID).Scan(&stored); err != nil {
			return err
		}
		start = end
		switch {
		case fallback && stored != "realized":
			result.Duplicates++
			continue
		case !fallback && stored == "realized":
			var note, previous string
			rowID := "ibkr-realized-" + closeID
			err := tx.QueryRowContext(ctx, "SELECT note,ibkr_close_id FROM trades WHERE id = ?", rowID).Scan(&note, &previous)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if err == nil {
				changes.Record(rowID, (Lot{ID: rowID, CloseID: previous}).Key(), "close:"+closeID)
			}
			if _, err := tx.ExecContext(ctx, "DELETE FROM trades WHERE id = ?", rowID); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE ibkr_closings SET fingerprint = ? WHERE id = ?", fingerprint, closeID); err != nil {
				return err
			}
			if previous == closeID && !changes.Masked[rowID] && note != "" && note != "IBKR 已实现盈亏 · 缺开仓明细" {
				group[0].Note = note
			}
			result.Upgraded++
		case stored != fingerprint:
			if !automatic {
				return ErrConflictingMatch
			}
			// A different report window can pair an existing close with different lots.
			// Preserve the stored close and commit other verified groups in this batch.
			conflict := Conflict{Asset: group[0].Asset, Date: group[0].Date}
			for _, item := range group {
				conflict.Quantity += item.Quantity
			}
			result.Conflicts = append(result.Conflicts, conflict)
			continue
		}
		wroteClosing := false
		for _, item := range group {
			item.IBKRCloseID = closeID
			saved, err := Insert(ctx, tx, item.Trade)
			if err != nil {
				return err
			}
			count, err := saved.RowsAffected()
			if err != nil {
				return err
			}
			if count == 0 {
				updated, err := tx.ExecContext(ctx, `UPDATE trades SET ibkr_close_id = ?
					WHERE id = ? AND ibkr_close_id = ''`, closeID, item.ID)
				if err != nil {
					return err
				}
				n, err := updated.RowsAffected()
				if err != nil {
					return err
				}
				if n > 0 {
					changes.Record(item.ID, "trade:"+item.ID, "close:"+closeID)
				}
			} else {
				changes.Record(item.ID, "", "close:"+closeID)
			}
			if count == 0 && item.OpenDate != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET open_date = ?
					WHERE id = ? AND open_date = '' AND trade_date >= ?`, item.OpenDate, item.ID, item.OpenDate); err != nil {
					return err
				}
			}
			if count == 0 && item.OpenedAt != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET opened_at = ?
					WHERE id = ? AND opened_at = '' AND open_date = ?`, item.OpenedAt, item.ID, item.OpenDate); err != nil {
					return err
				}
			}
			if count == 0 && item.IBKROpenID != "" {
				if _, err := tx.ExecContext(ctx, `UPDATE trades SET ibkr_open_id = ?
					WHERE id = ? AND ibkr_open_id = '' AND open_date = ?`, item.IBKROpenID, item.ID, item.OpenDate); err != nil {
					return err
				}
			}
			wroteClosing = wroteClosing || count > 0
			result.Imported += int(count)
			result.Duplicates += 1 - int(count)
			if fallback {
				result.Realized += int(count)
			}
		}
		if wroteClosing {
			result.WrittenClosings = append(result.WrittenClosings, closeID)
		}
	}
	return nil
}
