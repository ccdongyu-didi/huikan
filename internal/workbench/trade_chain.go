package workbench

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/url"
	"time"

	"huikan/internal/ingestion"
	"huikan/internal/ledger"
	"huikan/internal/query"
)

func (s *service) tradeChain(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	u, ok := r.Context().Value(workspaceIdentity{}).(identity)
	if !ok || (u.ID == 0 && !u.Guest) {
		writeError(w, 401, "请重新登录")
		return
	}
	if r.Header.Get("X-Workspace") != u.Scope() {
		w.Header().Set("X-Workspace-Changed", "1")
		writeError(w, 409, "工作台已切换，请刷新")
		return
	}
	q, err := url.ParseQuery(r.URL.RawQuery)
	id, event := q.Get("lotId"), q.Get("event")
	if err != nil || len(q) != 2 || len(q["lotId"]) != 1 || len(q["event"]) != 1 || !ledger.ValidID(id) || event != "open" && event != "close" {
		writeError(w, 400, "请选择有效成交")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	result, err := s.queries().TradeChain(ctx, id, event == "open", latestCompletedSession(), ingestion.ReadChainArchive)
	switch {
	case ctx.Err() != nil:
		writeError(w, 503, "交易链路读取超时，请重试")
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, 404, "交易不可用，请刷新")
	case errors.Is(err, query.ErrChainChanged):
		writeError(w, 409, err.Error())
	case err != nil:
		writeError(w, 500, "无法核对交易链路，请重试")
	default:
		writeJSON(w, 200, result)
	}
}
