package workbench

import (
	"context"
	"database/sql"
	"net/http"
	"strings"

	"huikan/internal/ingestion"
	"huikan/internal/market"
	"huikan/internal/workspace"
)

type memberStore = workspace.Store[service]

func newMemberStore(connect func(string) (*sql.DB, error)) *memberStore {
	return memberServices(connect, nil, nil)
}

func memberServices(connect func(string) (*sql.DB, error), fetch ingestion.FlexReportFetcher, history *market.History) *memberStore {
	return workspace.New(connect, func(db *sql.DB, demo bool, folder string) (*service, error) {
		s := &service{db: db, member: true, demo: demo, history: history}
		if !demo {
			if err := initializeReview(db); err != nil {
				return nil, err
			}
			s.intake = ingestion.NewPersonal(db, folder)
			s.ingest().FetchReport = fetch
			if err := s.intake.CloseInterruptedMemberRuns(); err != nil {
				return nil, err
			}
		}
		return s, nil
	})
}

// Guest ledger access stays read-only. The single Agent POST uses per-page
// memory and never resolves a signed-in user or a member workspace.
func (a *authServer) serveGuest(w http.ResponseWriter, r *http.Request) {
	u := identity{Guest: true, Username: "游客", Demo: true, Available: true}
	r = r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, u))
	if r.URL.Path == "" {
		r.URL.Path = "/"
	}
	p := r.URL.Path
	if p == "/" || strings.HasPrefix(p, "/assets/") {
		serveApp(w, r)
		return
	}
	if scope := r.Header.Get("X-Workspace"); scope != "" && scope != u.Scope() {
		w.Header().Set("X-Workspace-Changed", "1")
		writeError(w, 409, "工作台已切换，请刷新")
		return
	}
	if p == "/api/agent" && r.Method == http.MethodPost {
		a.guestAgentAPI(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeError(w, 403, "游客模式仅供查看")
		return
	}
	switch p {
	case "/api/me":
		writeJSON(w, 200, u)
		return
	case tradeViewPath, "/api/trades", "/api/trade-chain", "/api/positions", "/api/risk", "/api/risk/budget", "/api/risk/stress",
		"/api/ibkr/nav", "/api/ibkr/nav/adjusted", "/api/ibkr/drawdown/trades", "/api/market/candles", "/api/leaps/research":
	default:
		writeError(w, 403, "游客模式不支持此操作")
		return
	}
	if a.members == nil {
		writeError(w, 503, "模拟数据暂时不可用")
		return
	}
	s, err := a.members.OpenGuest()
	if err != nil {
		writeError(w, 503, "模拟数据暂时不可用")
		return
	}
	s.handleAPI(w, r)
}

func guestRequest(r *http.Request) bool {
	u, _ := r.Context().Value(workspaceIdentity{}).(identity)
	return u.Guest
}

// New handlers stay private until their use of credentials and storage is reviewed.
func memberAllowed(path string, method string, demo bool) bool {
	switch path {
	case schedulePath:
		return !demo && (method == http.MethodGet || method == http.MethodPut)
	case "/api/ibkr/flex-config":
		return !demo && (method == http.MethodGet || method == http.MethodPut || method == http.MethodDelete)
	case "/api/import/ibkr/sync", "/api/ibkr/nav/sync", "/api/ibkr/cash-flow/sync", "/api/pmcc/positions/sync":
		return !demo && method == http.MethodPost
	case "/api/ibkr/refresh":
		return !demo && (method == http.MethodGet || method == http.MethodPost)
	case "/api/ibkr/coverage", "/api/ibkr/sources":
		return !demo && method == http.MethodGet
	case "/api/ibkr/runs", "/api/ibkr/import-activity", "/api/import/ibkr/history", "/api/import/ibkr/sync/status":
		return method == http.MethodGet
	case tradeViewPath:
		return method == http.MethodGet || !demo && method == http.MethodPost
	case groupsPath:
		return !demo && (method == http.MethodGet || method == http.MethodPut || method == http.MethodPatch)
	case "/api/trade-chain":
		return method == http.MethodGet
	case "/api/trades":
		return !demo || method == "GET"
	case "/api/agent":
		return method == http.MethodPost
	case "/api/positions", "/api/risk", "/api/risk/budget", "/api/risk/stress",
		"/api/market/candles", "/api/market/spy", "/api/leaps/research",
		"/api/ibkr/nav", "/api/ibkr/nav/adjusted", "/api/ibkr/drawdown/trades":
		return true
	case "/api/import/ibkr", "/api/pmcc/positions/import", "/api/ibkr/nav/import", "/api/ibkr/cash-flow/import":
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
