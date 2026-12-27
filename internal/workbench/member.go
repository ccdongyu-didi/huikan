package workbench

import (
	"database/sql"
	"net/http"
	"strings"

	"huikan/internal/workspace"
)

type memberStore = workspace.Store[service]

func newMemberStore(connect func(string) (*sql.DB, error)) *memberStore {
	return workspace.New(connect, func(db *sql.DB, demo bool) *service { return &service{db: db, member: true, demo: demo} })
}

// New handlers stay private until their use of credentials and storage is reviewed.
func memberAllowed(path string, method string, demo bool) bool {
	switch path {
	case "/api/trade-chain":
		return method == http.MethodGet
	case "/api/trades":
		return !demo || method == "GET"
	case "/api/agent", "/api/positions", "/api/risk", "/api/risk/budget", "/api/risk/stress",
		"/api/market/candles", "/api/market/spy", "/api/leaps/research",
		"/api/ibkr/nav", "/api/ibkr/nav/adjusted", "/api/ibkr/drawdown/trades",
		"/api/ibkr/runs", "/api/ibkr/import-activity", "/api/import/ibkr/history", "/api/import/ibkr/sync/status":
		return true
	case "/api/import/ibkr", "/api/pmcc/positions/import", "/api/ibkr/nav/import", "/api/ibkr/cash-flow/import", "/api/leaps/import":
		return !demo
	}
	return !demo && strings.HasPrefix(path, "/api/trades/")
}

func (a *authServer) serveMember(w http.ResponseWriter, r *http.Request, u identity) {
	p := r.URL.Path
	if p == "/api/workspace/switch" && r.Method == "POST" {
		if r.Header.Get("X-Workspace") != u.Scope() {
			writeError(w, 409, "请刷新工作台")
			return
		}
		if err := a.identities().Switch(u); err != nil {
			writeError(w, 409, "空间已变化，请刷新工作台")
			return
		}
		w.WriteHeader(204)
		return
	}
	if p == "/" || p == "/index.html" || strings.HasPrefix(p, "/assets/") {
		serveApp(w, r)
		return
	}
	if !memberAllowed(p, r.Method, u.Demo) {
		writeError(w, 403, "当前空间不支持此操作")
		return
	}
	s, err := a.members.Open(u)
	if err != nil {
		writeError(w, 503, "个人空间暂时不可用")
		return
	}
	if p == "/api/ibkr/nav/import" || p == "/api/ibkr/cash-flow/import" {
		s.ingest().UploadStatement(w, r)
		return
	}
	s.handleAPI(w, r)
}
