package query

import (
	"context"
	"database/sql"
	"errors"

	accountdata "huikan/internal/account"
	"huikan/internal/ledger"
	"huikan/internal/positions"
	"huikan/internal/risk"
)

var ErrAccount = errors.New("账户或币种不可用")

type RiskReport struct {
	Drawdown     *float64                    `json:"drawdown,omitempty"`
	DataGaps     []risk.DataGap              `json:"dataGaps"`
	Accounts     []risk.Account              `json:"accounts"`
	Account      *risk.Account               `json:"account,omitempty"`
	TargetDate   string                      `json:"targetDate"`
	SnapshotDate string                      `json:"snapshotDate"`
	Adjusted     []accountdata.AdjustedPoint `json:"adjusted"`
}

func (s Service) Risk(ctx context.Context, id, currency, target string) (RiskReport, error) {
	report := RiskReport{TargetDate: target, DataGaps: []risk.DataGap{}}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	accounts, err := accountdata.ReadAccounts(ctx, tx)
	if err != nil {
		return report, err
	}

	latest, err := positions.LatestDates(ctx, tx, target)
	if err != nil {
		return report, err
	}
	dates := make(map[string]string)
	known := make(map[string]bool)
	for _, a := range accounts {
		known[a.ID] = true
	}
	for _, item := range latest {
		dates[item.Account] = item.Date
		if !known[item.Account] {
			accounts = append(accounts, risk.Account{ID: item.Account, Currency: "USD"})
		}
	}
	// Accounts with assigned trades but no reports still need a sync entry.
	unreported, err := unreportedStrategyAccounts(ctx, tx, target)
	if err != nil {
		return report, err
	}
	accounts = append(accounts, unreported...)

	report.Accounts = accounts
	report.Account = risk.SelectAccount(id, currency, accounts)
	if (id != "" || currency != "") && (report.Account == nil || report.Account.ID != id || currency != "" && report.Account.Currency != currency) {
		return RiskReport{}, ErrAccount
	}
	if report.Account == nil {
		return report, nil
	}
	account := report.Account
	report.SnapshotDate = dates[account.ID]
	report.Adjusted, err = accountdata.ReadAdjustedNAVTx(ctx, tx, account.ID, account.Currency)
	if err != nil {
		return report, err
	}

	report.Drawdown = risk.CurrentDrawdown(report.Adjusted)
	report.DataGaps = risk.DataGaps(*account, target, report.SnapshotDate, report.Adjusted)
	return report, nil
}

// Match only trade identifiers. Reading full fills would couple the dashboard
// to PMCC parsing and pricing even when it only needs the account selector.
func unreportedStrategyAccounts(ctx context.Context, tx *sql.Tx, target string) ([]risk.Account, error) {
	legs, err := tx.QueryContext(ctx, "SELECT open_id FROM pmcc_strategy_legs")
	if err != nil {
		return nil, err
	}
	defer legs.Close()
	assigned := map[string]bool{}
	for legs.Next() {
		var id string
		if err := legs.Scan(&id); err != nil {
			return nil, err
		}
		assigned[id] = true
	}
	if err := legs.Err(); err != nil || len(assigned) == 0 {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT account,trade_id FROM ibkr_trade_executions
   WHERE account NOT IN (SELECT account FROM ibkr_daily_nav)
     AND account NOT IN (SELECT account FROM pmcc_position_days WHERE report_date<=?)
   ORDER BY account`, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var accounts []risk.Account
	for rows.Next() {
		var account, id string
		if err := rows.Scan(&account, &id); err != nil {
			return nil, err
		}
		if len(accounts) > 0 && accounts[len(accounts)-1].ID == account {
			continue
		}
		if assigned[ledger.CloseKey(account, id)] {
			accounts = append(accounts, risk.Account{ID: account, Currency: "USD"})
		}
	}
	return accounts, rows.Err()
}
