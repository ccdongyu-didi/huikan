package ingestion

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"huikan/internal/ledger"
)

// ReviewDate deliberately carries no credentials, source payload or configuration key.
type ReviewDate struct {
	Stamp       string `json:"-"`
	Source      string
	ArchiveDate string
	Contract    string
	Time        string
}

// ReviewDates locates the original execution even if its date has been corrected.
// An incomplete backfill may have already replaced just a subset of the archive.
func ReviewDates(ctx context.Context, tx *sql.Tx, closings map[string]*ledger.ReviewClosing) (map[string]ReviewDate, error) {
	job, err := readBackfill(ctx, tx)
	if err != nil {
		return nil, err
	}
	result := make(map[string]ReviewDate, len(closings))
	byAccount := map[string][]string{}
	for ref, c := range closings {
		d := ReviewDate{Source: "ledger_only"}
		switch {
		case c.Conflict:
			d.Source = "conflict"
		case strings.HasPrefix(ref, "trade:"):
			d.Source = "manual"
		case c.Account == "":
			d.Source = "unmapped"
		case job == nil || job.ConfigKey == "":
		case job.Status != "completed" && job.Status != "partial":
			d.Source = "backfill_active"
		default:
			byAccount[c.Account] = append(byAccount[c.Account], strings.TrimPrefix(ref, "close:"))
		}
		result[ref] = d
	}
	for account, ids := range byAccount {
		sort.Strings(ids)
		for len(ids) > 0 {
			n := min(256, len(ids))
			if err := readReviewDates(ctx, tx, job.ConfigKey, account, ids[:n], closings, result); err != nil {
				return nil, err
			}
			ids = ids[n:]
		}
	}
	return result, nil
}

func readReviewDates(ctx context.Context, tx *sql.Tx, key, account string, ids []string, closings map[string]*ledger.ReviewClosing, out map[string]ReviewDate) error {
	args := []any{key, account}
	for _, id := range ids {
		args = append(args, id)
	}
	// Only the placeholder count varies. Never bind a date as a lookup key.
	const prefix = `SELECT r.close_key,e.trade_id,e.trade_date,e.payload
 FROM ibkr_trade_execution_refs r JOIN ibkr_trade_executions e
 ON e.config_key=r.config_key AND e.account=r.account AND e.trade_id=r.trade_id
 WHERE r.config_key=? AND r.account=? AND r.close_key IN (?`
	rows, err := tx.QueryContext(ctx, prefix+strings.Repeat(",?", len(ids)-1)+")", args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id, closeID, date string
		var raw []byte
		if err := rows.Scan(&closeID, &id, &date, &raw); err != nil {
			return err
		}
		var x Execution
		if err = json.Unmarshal(raw, &x); err != nil {
			return err
		}
		ref := "close:" + closeID
		c := closings[ref]
		d := ReviewDate{Source: "conflict", ArchiveDate: date, Stamp: fmt.Sprintf("%x", sha256.Sum256(append([]byte(key+"\x00"), raw...)))}
		out[ref] = d
		f, err := ParseIBKRFill(x)
		if err != nil || c == nil || x.ID != id || x.Account != account || ledger.CloseKey(account, id) != closeID ||
			x.Level != "EXECUTION" || x.Currency != "USD" || x.Category != "OPT" || x.Position == "O" {
			continue
		}
		d.ArchiveDate = f.Item.Date
		out[ref] = d
		if f.Item.Date != date || date != c.Date || c.Asset != f.Item.Asset || c.Side != f.Item.Side ||
			c.Expiration != "" && c.Expiration != f.Item.Expiration || c.Strike > 0 && c.Strike != f.Item.Strike ||
			c.OptionType != "" && c.OptionType != f.Item.OptionType || c.Multiplier > 0 && c.Multiplier != f.Item.Multiplier {
			continue
		}
		d.Contract = x.Contract
		d.Time = f.At.Format("15:04:05")
		d.Source = "broker_verified"
		if x.TradeDate == "" {
			d.Source = "report_fallback"
		}
		out[ref] = d
	}
	return rows.Err()
}
