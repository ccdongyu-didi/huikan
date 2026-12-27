package workbench

import (
	"context"
	"net/http"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/query"
)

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
	scope, err := s.readDrawdownTradeScope(r.Context(), account, calendar.Range{From: from, To: to})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法核对平仓记录的账户归属")
		return
	}
	writeJSON(w, http.StatusOK, scope)
}

func (s *service) readDrawdownTradeScope(ctx context.Context, account string, dates calendar.Range) (query.DrawdownTradeScope, error) {
	scope, err := s.queries().DrawdownTrades(ctx, account, dates.From, dates.To)
	if err != nil {
		return scope, err
	}
	scope.Covered, err = s.ingest().CoversTrades(ctx, account, dates)
	return scope, err
}
