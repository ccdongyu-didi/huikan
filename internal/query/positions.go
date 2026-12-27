package query

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"huikan/internal/positions"
)

func (s Service) Positions(ctx context.Context, account, target string) (positions.Report, error) {
	report := positions.Report{Target: target, Accounts: []string{}, Rows: []positions.Row{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `SELECT account FROM pmcc_position_days WHERE report_date<=?
 UNION SELECT account FROM ibkr_daily_nav UNION SELECT account FROM ibkr_trade_executions ORDER BY account`, target)
	if err != nil {
		return report, err
	}
	defer rows.Close()
	for rows.Next() {
		var a string
		if err := rows.Scan(&a); err != nil {
			return report, err
		}
		if a != "" {
			report.Accounts = append(report.Accounts, a)
		}
	}
	if err := rows.Err(); err != nil {
		return report, err
	}
	if account != "" && !slices.Contains(report.Accounts, account) {
		return report, positions.ErrAccount
	}
	if account == "" && len(report.Accounts) > 0 {
		account = report.Accounts[0]
	}
	report.Account = account

	day, err := positions.LatestTx(ctx, tx, account, target)
	if errors.Is(err, sql.ErrNoRows) {
		return report, nil
	}
	if err != nil {
		return report, err
	}
	// The list requires an explicit positions map. Stress also accepts legacy null portfolios.
	if day.Positions == nil {
		return report, errors.New("持仓快照无效")
	}
	facts, err := contractFacts(ctx, tx, day)
	if err != nil {
		return report, err
	}
	if err := tx.Commit(); err != nil {
		return report, err
	}
	report.Populate(day, facts)
	return report, nil
}

// Keep the archive projection at the query boundary. Use the actual snapshot date,
// even if the requested date is later. Quantities always come from the snapshot.
func contractFacts(ctx context.Context, tx *sql.Tx, day positions.Snapshot) (map[string]*positions.ContractFacts, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM ibkr_trade_executions WHERE account=? AND trade_date<=? ORDER BY trade_date, trade_id`, day.Account, day.Date)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	facts := make(map[string]*positions.ContractFacts)
	for rows.Next() {
		var raw []byte
		var fill positions.Execution
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &fill); err != nil {
			return nil, err
		}
		positions.MergeExecution(facts, day, fill)
	}
	return facts, rows.Err()
}
