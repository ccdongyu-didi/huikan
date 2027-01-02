package query

import (
	"context"
	"slices"

	"huikan/internal/ledger"
)

type DrawdownTradeScope struct {
	Matched []string `json:"matched"`
	Other   []string `json:"other"`
	Covered bool     `json:"covered"`
}

func (s Service) DrawdownTrades(ctx context.Context, account, from, to string) (DrawdownTradeScope, error) {
	return DrawdownTrades(ctx, s.db, account, from, to)
}
func DrawdownTrades(ctx context.Context, db closingReader, account, from, to string) (DrawdownTradeScope, error) {
	scope := DrawdownTradeScope{Matched: []string{}, Other: []string{}}
	owners := make(map[string]string)
	rows, err := db.QueryContext(ctx, `
		SELECT a.account, a.close_id, 0
		FROM ibkr_close_accounts a JOIN trades t ON t.ibkr_close_id = a.close_id
		WHERE t.trade_date BETWEEN ? AND ?
		UNION ALL
		SELECT account, trade_id, 1 FROM ibkr_trade_executions WHERE trade_date BETWEEN ? AND ?`,
		from, to, from, to)
	if err != nil {
		return scope, err
	}
	defer rows.Close()
	for rows.Next() {
		var owner, id string
		var archived bool
		if err := rows.Scan(&owner, &id, &archived); err != nil {
			return scope, err
		}
		if archived {
			id = ledger.CloseKey(owner, id)
		}
		owners[id] = owner
	}
	if err := rows.Err(); err != nil {
		return scope, err
	}
	for id, owner := range owners {
		if owner == account {
			scope.Matched = append(scope.Matched, id)
		} else {
			scope.Other = append(scope.Other, id)
		}
	}
	slices.Sort(scope.Matched)
	slices.Sort(scope.Other)
	return scope, nil
}
