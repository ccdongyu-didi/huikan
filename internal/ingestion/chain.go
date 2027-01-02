package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"

	"huikan/internal/ledger"
)

// ReadChainArchive never consults Flex credentials or starts a job. The selected
// workspace's stored configuration and the caller's transaction bound every read.
func ReadChainArchive(ctx context.Context, tx *sql.Tx, a ledger.ChainLot, target string) (ledger.ChainArchive, error) {
	return readContractArchive(ctx, tx, a, target, "")
}

// ReadReviewArchive uses the execution identity that ReviewDates verified in
// this same snapshot. A stale opening on one earlier closing is not the start
// of every later cycle. The ledger checks each candidate's own FIFO evidence.
func ReadReviewArchive(ctx context.Context, tx *sql.Tx, a ledger.ChainLot, target string, proof ReviewDate) (ledger.ChainArchive, error) {
	if proof.Source != "broker_verified" || proof.Contract == "" || proof.ArchiveDate != a.Date {
		return ledger.ChainArchive{Issue: "LEDGER_MISMATCH"}, nil
	}
	return readContractArchive(ctx, tx, a, target, proof.Contract)
}

func readContractArchive(ctx context.Context, tx *sql.Tx, a ledger.ChainLot, target, knownContract string) (ledger.ChainArchive, error) {
	arc := ledger.ChainArchive{Issue: "NO_ARCHIVE"}
	job, err := readBackfill(ctx, tx)
	if err != nil || job == nil || job.ConfigKey == "" {
		return arc, err
	}
	if job.Status != "completed" && job.Status != "partial" {
		arc.Issue = "BACKFILL_ACTIVE"
		return arc, nil
	}
	arc.Issue = "GAP"
	for _, w := range tradeArchiveCoverage(job)[a.Account] {
		if w.Dates.From <= a.Date && a.Date <= min(target, w.Dates.To) {
			arc.From, arc.To = w.Dates.From, min(target, w.Dates.To, a.Expiration)
			break
		}
	}
	if arc.From == "" || knownContract == "" && a.OpenDate != "" && a.OpenDate < arc.From {
		return arc, nil
	}
	arc.Contract = knownContract
	if knownContract == "" {
		// Resolve the broker contract from the actual close, never from symbol alone.
		rows, err := tx.QueryContext(ctx, `SELECT trade_id,payload FROM ibkr_trade_executions WHERE config_key=? AND account=? AND trade_date=?`, job.ConfigKey, a.Account, a.Date)
		if err != nil {
			return arc, err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			var data []byte
			if err := rows.Scan(&id, &data); err != nil {
				return arc, err
			}
			if ledger.CloseKey(a.Account, id) != a.IBKRCloseID {
				continue
			}
			var x Execution
			if err := json.Unmarshal(data, &x); err != nil {
				return arc, err
			}
			if x.Account == a.Account && x.ID == id {
				arc.Contract = x.Contract
			}
		}
		if err := rows.Err(); err != nil {
			return arc, err
		}
	}
	arc.Issue = "LEDGER_MISMATCH"
	if arc.Contract == "" {
		return arc, nil
	}
	// Narrow on the serialized conid in SQL before returning payloads across
	// the connection. JSON_EXTRACT on both sides keeps SQLite and MySQL
	// string comparisons equivalent, including escaped IDs.
	contract, err := json.Marshal(arc.Contract)
	if err != nil {
		return arc, err
	}
	history, err := tx.QueryContext(ctx, `SELECT trade_id,trade_date,payload FROM ibkr_trade_executions
 WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?
 AND JSON_EXTRACT(payload,'$.Contract')=JSON_EXTRACT(?,'$')`, job.ConfigKey, a.Account, arc.From, arc.To, string(contract))
	if err != nil {
		return arc, err
	}
	defer history.Close()
	var fills []Fill
	for history.Next() {
		var id, date string
		var data []byte
		if err := history.Scan(&id, &date, &data); err != nil {
			return arc, err
		}
		var x Execution
		if err := json.Unmarshal(data, &x); err != nil {
			return arc, err
		}
		if x.Contract != arc.Contract {
			continue
		}
		if x.Account != a.Account || x.ID != id || x.Currency != "USD" || x.Category != "OPT" || x.Level != "EXECUTION" {
			return arc, nil
		}
		f, err := ParseIBKRFill(x)
		if err != nil || f.Item.Date != date {
			return arc, nil
		}
		fills = append(fills, f)
	}
	if err := history.Err(); err != nil {
		return arc, err
	}
	arc.Fills = ledgerExecutions(fills)
	arc.Issue = ""
	return arc, nil
}
