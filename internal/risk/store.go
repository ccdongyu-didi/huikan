package risk

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var budgetAmount = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,2})?$`)

var ErrFloor = errors.New("请输入非负美元金额，整数最多 12 位，小数最多两位")

func SetFloor(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id, amount string, clear bool) error {
	if clear {
		if amount != "" {
			return ErrFloor
		}
		_, err := db.ExecContext(ctx, "DELETE FROM risk_budgets WHERE account=? AND currency='USD'", id)
		return err
	}
	if !budgetAmount.MatchString(amount) {
		return ErrFloor
	}
	dollars, fraction, _ := strings.Cut(amount, ".")
	value, err := strconv.ParseInt(dollars+(fraction + "00")[:2], 10, 64)
	if err != nil {
		return ErrFloor
	}
	_, err = db.ExecContext(ctx, `INSERT INTO risk_budgets VALUES (?,'USD',?) AS incoming ON DUPLICATE KEY UPDATE floor_cents=incoming.floor_cents`, id, value)
	return err
}

func SelectAccount(id, currency string, accounts []Account) *Account {
	if len(accounts) == 0 {
		return nil
	}

	for i, a := range accounts {
		if a.ID == id && (currency == "" || a.Currency == currency) {
			return &accounts[i]
		}
	}
	return &accounts[0]
}
