package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"huikan/internal/ledger"
)

type archiveKey struct{ Config, Account, Trade string }

func indexExecution(ctx context.Context, tx *sql.Tx, k archiveKey) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO ibkr_trade_execution_refs(config_key,account,close_key,trade_id) VALUES (?,?,?,?)
 AS incoming ON DUPLICATE KEY UPDATE close_key=incoming.close_key`, k.Config, k.Account, ledger.CloseKey(k.Account, k.Trade), k.Trade)
	return err
}

// IndexReviewBatch walks the original primary key, not the potentially
// corrected execution date. The workspace initializer persists its cursor.
func IndexReviewBatch(ctx context.Context, tx *sql.Tx, cursor string) (string, bool, error) {
	var last archiveKey
	if cursor != "" {
		if err := json.Unmarshal([]byte(cursor), &last); err != nil {
			return "", false, err
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT config_key,account,trade_id FROM ibkr_trade_executions
 WHERE (config_key,account,trade_id)>(?,?,?) ORDER BY config_key,account,trade_id LIMIT 256`, last.Config, last.Account, last.Trade)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	var keys []archiveKey
	for rows.Next() {
		var k archiveKey
		if err = rows.Scan(&k.Config, &k.Account, &k.Trade); err != nil {
			return "", false, err
		}
		keys = append(keys, k)
	}
	if err = rows.Err(); err != nil {
		return "", false, err
	}
	for _, k := range keys {
		if err = indexExecution(ctx, tx, k); err != nil {
			return "", false, err
		}
	}
	if len(keys) == 256 {
		b, err := json.Marshal(keys[len(keys)-1])
		return string(b), false, err
	}
	var missing, extra bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM ibkr_trade_executions e LEFT JOIN ibkr_trade_execution_refs r
 ON e.config_key=r.config_key AND e.account=r.account AND e.trade_id=r.trade_id WHERE r.trade_id IS NULL),
 EXISTS(SELECT 1 FROM ibkr_trade_execution_refs r LEFT JOIN ibkr_trade_executions e
 ON e.config_key=r.config_key AND e.account=r.account AND e.trade_id=r.trade_id WHERE e.trade_id IS NULL)`).Scan(&missing, &extra)
	if err != nil {
		return "", false, err
	}
	if missing || extra {
		return "", false, errors.New("归档索引与原始执行不一致")
	}
	return "", true, nil
}
func recordReplacedExecutions(ctx context.Context, tx *sql.Tx, changes *TradeChanges, key, account, from, to string) error {
	rows, err := tx.QueryContext(ctx, `SELECT trade_id FROM ibkr_trade_executions WHERE config_key=? AND account=? AND trade_date BETWEEN ? AND ?`, key, account, from, to)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		changes.Archive["close:"+ledger.CloseKey(account, id)] = true
	}
	return rows.Err()
}
