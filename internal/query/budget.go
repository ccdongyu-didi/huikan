package query

import (
	"context"
	"database/sql"
	"errors"

	"huikan/internal/account"
	"huikan/internal/calendar"
	"huikan/internal/risk"
)

var ErrCash = errors.New("读取资金记录失败")

type Budget struct {
	Warning *risk.BudgetWarning
	NAV     sql.NullFloat64
	Date    sql.NullString
	Cents   sql.NullInt64
}

func (s Service) Budget(ctx context.Context, id, target string) (Budget, error) {
	var b Budget
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return b, err
	}
	defer tx.Rollback()
	b, err = readBudget(ctx, tx, id)
	if err != nil {
		return b, err
	}
	points, err := account.ReadAdjustedNAVTx(ctx, tx, id, "USD")
	if err != nil {
		return b, ErrCash
	}
	if err := tx.Commit(); err != nil {
		return b, err
	}
	b.Warning = risk.BudgetDrawdown(points, target)
	return b, nil
}

// CheckBudgetAccount checks the same eligibility as Budget without reading cash history.
func (s Service) CheckBudgetAccount(ctx context.Context, id string) error {
	_, err := readBudget(ctx, s.db, id)
	return err
}

type rowReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readBudget(ctx context.Context, db rowReader, id string) (Budget, error) {
	var b Budget
	err := db.QueryRowContext(ctx, `SELECT n.nav,n.report_date,b.floor_cents FROM (SELECT ? AS account) a
 LEFT JOIN ibkr_daily_nav n ON n.account=a.account AND n.currency='USD'
 LEFT JOIN risk_budgets b ON b.account=a.account AND b.currency='USD'
 WHERE n.report_date IS NOT NULL OR EXISTS (SELECT 1 FROM pmcc_position_days WHERE account=a.account)
 ORDER BY n.report_date DESC LIMIT 1`, id).Scan(&b.NAV, &b.Date, &b.Cents)
	return b, err
}

// BudgetDates returns newest-first candidates. The rows close before valuation.
func (s Service) BudgetDates(ctx context.Context, id, target string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT n.report_date FROM ibkr_daily_nav n
 JOIN pmcc_position_days p USING(account,report_date)
 WHERE n.account=? AND n.currency='USD' AND n.nav>0 AND n.report_date<?
 ORDER BY n.report_date DESC`, id, target)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var dates []string
	for rows.Next() {
		var date string
		if err := rows.Scan(&date); err != nil {
			return nil, err
		}
		if calendar.IsSession(date) {
			dates = append(dates, date)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return dates, nil
}
