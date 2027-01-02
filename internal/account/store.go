package account

import (
	"context"
	"database/sql"
	"regexp"
	"time"

	"huikan/internal/calendar"
)

type AccountCurrency struct {
	Account  string `json:"account"`
	Currency string `json:"currency"`
}

type CashFlowPeriod struct {
	AccountCurrency
	Range calendar.Range
	Days  []CashFlowDay
}

func SaveNAV(ctx context.Context, db *sql.DB, points []NAVPoint) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := WriteNAV(ctx, tx, points); err != nil {
		return err
	}
	return tx.Commit()
}

func WriteNAV(ctx context.Context, tx *sql.Tx, points []NAVPoint) error {
	syncedAt := time.Now().UTC().Format(time.RFC3339Nano)
	for _, point := range points {
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_daily_nav (account, report_date, currency, nav, synced_at)
			VALUES (?, ?, ?, ?, ?) AS incoming ON DUPLICATE KEY UPDATE nav = incoming.nav, synced_at = incoming.synced_at`,
			point.Account, point.Date, point.Currency, point.NAV, syncedAt); err != nil {
			return err
		}
	}
	return nil
}

func SaveCashFlow(ctx context.Context, db *sql.DB, periods []CashFlowPeriod) (int, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	days, err := WriteCashFlow(ctx, tx, periods)
	if err != nil {
		return 0, err
	}
	return days, tx.Commit()
}

// WriteCashFlow lets incremental ingestion commit the verified periods and
// their task receipts together, using the caller's transaction.
func WriteCashFlow(ctx context.Context, tx *sql.Tx, periods []CashFlowPeriod) (int, error) {
	days := 0
	for _, period := range periods {
		if _, err := tx.ExecContext(ctx, `DELETE FROM ibkr_cash_flow_days
			WHERE account=? AND currency=? AND report_date BETWEEN ? AND ?`,
			period.Account, period.Currency, period.Range.From, period.Range.To); err != nil {
			return 0, err
		}
		for _, day := range period.Days {
			if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_cash_flow_days VALUES (?, ?, ?, ?, ?)`,
				period.Account, period.Currency, day.Date, day.Deposits, day.Withdrawals); err != nil {
				return 0, err
			}
			days++
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO ibkr_cash_flow_periods VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE account=account`,
			period.Account, period.Currency, period.Range.From, period.Range.To); err != nil {
			return 0, err
		}
	}
	return days, nil
}

func ReadAdjustedNAV(ctx context.Context, db *sql.DB, account, currency string) ([]AdjustedPoint, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return ReadAdjustedNAVTx(ctx, tx, account, currency)
}
func ReadAdjustedNAVTx(ctx context.Context, tx *sql.Tx, account, currency string) ([]AdjustedPoint, error) {
	nav := make([]NAVPoint, 0)
	cash := make([]CashFlowDay, 0)
	periods := make([]calendar.Range, 0)
	for _, read := range []struct {
		query string
		scan  func(func(...any) error) error
	}{
		{`SELECT report_date, nav FROM ibkr_daily_nav WHERE account=? AND currency=? ORDER BY report_date`, func(scan func(...any) error) error {
			point := NAVPoint{Account: account, Currency: currency}
			if err := scan(&point.Date, &point.NAV); err != nil {
				return err
			}
			nav = append(nav, point)
			return nil
		}},
		{`SELECT report_date, deposits, withdrawals FROM ibkr_cash_flow_days WHERE account=? AND currency=? ORDER BY report_date`, func(scan func(...any) error) error {
			var day CashFlowDay
			if err := scan(&day.Date, &day.Deposits, &day.Withdrawals); err != nil {
				return err
			}
			cash = append(cash, day)
			return nil
		}},
		{`SELECT first_day, last_day FROM ibkr_cash_flow_periods WHERE account=? AND currency=? ORDER BY first_day`, func(scan func(...any) error) error {
			var period calendar.Range
			if err := scan(&period.From, &period.To); err != nil {
				return err
			}
			periods = append(periods, period)
			return nil
		}},
	} {
		rows, err := tx.QueryContext(ctx, read.query, account, currency)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			if err := read.scan(rows.Scan); err != nil {
				rows.Close()
				return nil, err
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return AdjustNAV(nav, cash, periods), nil
}

var currencyCode = regexp.MustCompile(`^[A-Z]{3}$`)

func ValidCurrency(code string) bool { return currencyCode.MatchString(code) }

type Summary struct {
	ID       string `json:"id"`
	Currency string `json:"currency"`
	NAVDate  string `json:"navDate"`
}

func ReadAccounts(ctx context.Context, tx *sql.Tx) ([]Summary, error) {
	rows, err := tx.QueryContext(ctx, `SELECT account, currency, MAX(report_date)
		FROM ibkr_daily_nav GROUP BY account, currency ORDER BY MAX(report_date) DESC, account, currency`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	accounts := make([]Summary, 0)
	for rows.Next() {
		var account Summary
		if err := rows.Scan(&account.ID, &account.Currency, &account.NAVDate); err != nil {
			return nil, err
		}
		accounts = append(accounts, account)
	}
	return accounts, rows.Err()
}

// ReadNAVTx selects the exact statement day. A zero NAV is distinct from sql.ErrNoRows.
func ReadNAVTx(ctx context.Context, tx *sql.Tx, id, currency, date string) (float64, error) {
	var nav float64
	err := tx.QueryRowContext(ctx, "SELECT nav FROM ibkr_daily_nav WHERE account=? AND currency=? AND report_date=?", id, currency, date).Scan(&nav)
	return nav, err
}

// InsertNAV requires a new row. Initialization must fail on existing data.
func InsertNAV(ctx context.Context, tx *sql.Tx, account, date, currency string, nav float64, syncedAt string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO ibkr_daily_nav (account,report_date,currency,nav,synced_at) VALUES(?,?,?,?,?)", account, date, currency, nav, syncedAt)
	return err
}

// InsertCashFlowPeriod requires a new row. Initialization must fail on existing data.
func InsertCashFlowPeriod(ctx context.Context, tx *sql.Tx, account, currency, from, to string) error {
	_, err := tx.ExecContext(ctx, "INSERT INTO ibkr_cash_flow_periods (account,currency,first_day,last_day) VALUES(?,?,?,?)", account, currency, from, to)
	return err
}

func ClearGuestSample(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "DELETE FROM ibkr_daily_nav WHERE account='DEMO' AND synced_at='demo'"); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM ibkr_cash_flow_periods WHERE account='DEMO' AND currency='USD'")
	return err
}
