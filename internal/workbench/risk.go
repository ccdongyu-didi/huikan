package workbench

import (
	"context"
	"database/sql"
	"log"
	"net/http"
)

const (
	riskScenarioRate  = .04
	riskScenarioYield = .01
)

type riskAccount struct {
	ID       string `json:"id"`
	Currency string `json:"currency"`
	NAVDate  string `json:"navDate"`
}

type riskDataGap struct {
	Kind    string `json:"kind"`
	Target  string `json:"target"`
	Through string `json:"through,omitempty"`
}

type riskReport struct {
	DataGaps     []riskDataGap       `json:"dataGaps"`
	Accounts     []riskAccount       `json:"accounts"`
	Account      *riskAccount        `json:"account,omitempty"`
	TargetDate   string              `json:"targetDate"`
	SnapshotDate string              `json:"snapshotDate"`
	Adjusted     []ibkrAdjustedPoint `json:"adjusted"`
}

func readRiskAccounts(ctx context.Context, tx *sql.Tx) ([]riskAccount, error) {
	rows, err := tx.QueryContext(ctx, `SELECT account, currency, MAX(report_date)
		FROM ibkr_daily_nav GROUP BY account, currency ORDER BY MAX(report_date) DESC, account, currency`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := make([]riskAccount, 0)
	for rows.Next() {
		var account riskAccount
		if err := rows.Scan(&account.ID, &account.Currency, &account.NAVDate); err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

func riskDataGaps(account riskAccount, target, snapshot string, adjusted []ibkrAdjustedPoint) []riskDataGap {
	gaps := []riskDataGap{}
	if account.NAVDate < target {
		gaps = append(gaps, riskDataGap{Kind: "nav", Target: target, Through: account.NAVDate})
	}
	var reconciled string
	if len(adjusted) > 0 {
		reconciled = adjusted[len(adjusted)-1].Date
	}
	if account.NAVDate != "" && reconciled < account.NAVDate {
		gaps = append(gaps, riskDataGap{Kind: "cash", Target: account.NAVDate, Through: reconciled})
	}
	if snapshot != target {
		gaps = append(gaps, riskDataGap{Kind: "positions", Target: target, Through: snapshot})
	}
	return gaps
}

func (s *service) handleRisk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	report, err := s.loadRisk(r, pmccTargetDate())
	if err != nil {
		log.Printf("read risk workspace: %v", err)
		writeError(w, http.StatusInternalServerError, "暂时无法读取风险数据")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *service) loadRisk(r *http.Request, target string) (riskReport, error) {
	ctx := r.Context()
	report := riskReport{TargetDate: target, DataGaps: []riskDataGap{}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return report, err
	}
	defer tx.Rollback()
	accounts, err := readRiskAccounts(ctx, tx)
	if err != nil {
		return report, err
	}

	// Select snapshot dates without decoding strategy legs or valuing the portfolio.
	rows, err := tx.QueryContext(ctx, `SELECT account,MAX(report_date) FROM pmcc_position_days
		WHERE report_date<=? GROUP BY account ORDER BY account`, target)
	if err != nil {
		return report, err
	}
	defer rows.Close()
	dates := make(map[string]string)
	known := make(map[string]bool)
	for _, account := range accounts {
		known[account.ID] = true
	}
	for rows.Next() {
		var id, date string
		if err := rows.Scan(&id, &date); err != nil {
			return report, err
		}
		dates[id] = date
		if !known[id] {
			accounts = append(accounts, riskAccount{ID: id, Currency: "USD"})
		}
	}
	if err := rows.Err(); err != nil {
		return report, err
	}
	// Accounts with assigned trades but no reports still need a sync entry.
	unreported, err := unreportedStrategyAccounts(ctx, tx, target)
	if err != nil {
		return report, err
	}
	accounts = append(accounts, unreported...)
	if err := tx.Commit(); err != nil {
		return report, err
	}
	report.Accounts = accounts
	report.Account = selectRiskAccount(r, accounts)
	if report.Account == nil {
		return report, nil
	}
	account := report.Account
	report.SnapshotDate = dates[account.ID]
	report.Adjusted, err = s.readIBKRAdjustedNAV(ctx, account.ID, account.Currency)
	if err != nil {
		return report, err
	}

	report.DataGaps = riskDataGaps(*account, target, report.SnapshotDate, report.Adjusted)
	return report, nil
}

func selectRiskAccount(r *http.Request, accounts []riskAccount) *riskAccount {
	if len(accounts) == 0 {
		return nil
	}
	q := r.URL.Query()
	id, currency := q.Get("account"), q.Get("currency")
	for i, a := range accounts {
		if a.ID == id && (currency == "" || a.Currency == currency) {
			return &accounts[i]
		}
	}
	return &accounts[0]
}

// Match only trade identifiers. Reading full fills would couple the dashboard
// to PMCC parsing and pricing even when it only needs the account selector.
func unreportedStrategyAccounts(ctx context.Context, tx *sql.Tx, target string) ([]riskAccount, error) {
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
	var accounts []riskAccount
	for rows.Next() {
		var account, id string
		if err := rows.Scan(&account, &id); err != nil {
			return nil, err
		}
		if len(accounts) > 0 && accounts[len(accounts)-1].ID == account {
			continue
		}
		if assigned[ibkrCloseKey(account, id)] {
			accounts = append(accounts, riskAccount{ID: account, Currency: "USD"})
		}
	}
	return accounts, rows.Err()
}
