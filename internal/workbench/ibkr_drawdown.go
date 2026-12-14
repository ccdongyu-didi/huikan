package workbench

import (
	"context"
	"net/http"
	"slices"
	"time"
)

const ibkrCloseAccountSchema = `CREATE TABLE IF NOT EXISTS ibkr_close_accounts (
	close_id TEXT PRIMARY KEY,
	account TEXT NOT NULL
)`

type drawdownTradeScope struct {
	Matched []string `json:"matched"`
	Other   []string `json:"other"`
	Covered bool     `json:"covered"`
}

func (s *service) getDrawdownTradeScope(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	query := r.URL.Query()
	account, from, to := query.Get("account"), query.Get("from"), query.Get("to")
	start, startErr := time.Parse(time.DateOnly, from)
	end, endErr := time.Parse(time.DateOnly, to)
	if account == "" || len(account) > 128 || startErr != nil || endErr != nil || end.Before(start) {
		writeError(w, http.StatusBadRequest, "请选择账户和有效的回撤复盘范围")
		return
	}
	scope, err := s.readDrawdownTradeScope(r.Context(), account, reviewRange{From: from, To: to})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法核对平仓记录的账户归属")
		return
	}
	writeJSON(w, http.StatusOK, scope)
}

func (s *service) readDrawdownTradeScope(ctx context.Context, account string, dates reviewRange) (drawdownTradeScope, error) {
	scope := drawdownTradeScope{Matched: []string{}, Other: []string{}}
	owners := make(map[string]string)
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.account, a.close_id, 0
		FROM ibkr_close_accounts a JOIN trades t ON t.ibkr_close_id = a.close_id
		WHERE t.trade_date BETWEEN ? AND ?
		UNION ALL
		SELECT account, trade_id, 1 FROM ibkr_trade_executions WHERE trade_date BETWEEN ? AND ?`,
		dates.From, dates.To, dates.From, dates.To)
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
			id = ibkrCloseKey(owner, id)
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
	job, err := s.readTradeBackfill(ctx)
	if err != nil || job == nil || job.Status == "running" || job.Status == "paused" {
		return scope, err
	}
	for _, window := range tradeArchiveCoverage(job)[account] {
		if window.dates.From <= dates.From && window.dates.To >= dates.To {
			scope.Covered = true
			break
		}
	}
	return scope, nil
}
