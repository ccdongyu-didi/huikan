package workbench

import "net/http"

// These operations act on the active session's broker connection. The
// workspace header guards against writes from stale tabs, never selects a DB.
func flexEndpoint(path string) bool {
	switch path {
	case schedulePath, "/api/ibkr/flex-config", "/api/ibkr/flex-config/migrate",
		"/api/import/ibkr/sync", "/api/ibkr/nav/sync", "/api/ibkr/cash-flow/sync", "/api/pmcc/positions/sync",
		"/api/ibkr/refresh", "/api/ibkr/coverage", "/api/ibkr/sources",
		"/api/import/ibkr/backfill", "/api/ibkr/nav/backfill":
		return true
	}
	return false
}

// Keep report tracking and the distinction between manual uploads and
// automatic synchronization at the HTTP boundary.
func (s *service) handleIngestion(w http.ResponseWriter, r *http.Request) bool {
	if flexEndpoint(r.URL.Path) && r.URL.RawQuery != "" && !(r.URL.Path == "/api/ibkr/refresh" && r.Method == http.MethodPost) {
		writeError(w, 400, "此请求不接受地址参数")
		return true
	}
	h, _ := r.Context().Value(schedulerKey{}).(*scheduler)
	u, _ := r.Context().Value(workspaceIdentity{}).(identity)
	switch r.URL.Path {
	case schedulePath:
		if h == nil {
			writeError(w, 403, "当前空间不支持自动同步")
			return true
		}
		h.settings(w, r, s.ingest(), u)
	case "/api/ibkr/flex-config", "/api/ibkr/flex-config/migrate":
		if h != nil && r.Method != "GET" {
			gate := h.gate(u.ID)
			gate.Lock()
			defer gate.Unlock()
			if r.Method == "DELETE" {
				s.ingest().HandleFlexConfigWithDisconnect(w, r, func() {
					gate.stop()
					store := h.server.identities()
					if g, e := store.ScheduleFor(r.Context(), u); e == nil {
						_ = store.ClearSchedule(r.Context(), g)
					}
				})
				return true
			}
		}
		s.ingest().HandleFlexConfig(w, r)
	case "/api/ibkr/import-activity":
		s.ingest().GetIBKRImportActivity(w, r)
	case "/api/ibkr/runs":
		s.ingest().GetIBKRSyncRuns(w, r)
	case "/api/ibkr/coverage":
		s.ingest().GetIBKRCoverage(w, r)
	case "/api/ibkr/sources":
		s.ingest().GetIBKRSourceStatus(w, r)
	case "/api/ibkr/refresh":
		s.ingest().HandleIBKRRefresh(w, r)
	case "/api/ibkr/cash-flow/sync":
		s.ingest().TrackIBKRImport(w, r, "cash", true, s.ingest().SyncIBKRCashFlow)
	case "/api/pmcc/positions/import":
		s.ingest().TrackIBKRImport(w, r, "positions-xml", true, s.ingest().ImportPositions)
	case "/api/pmcc/positions/sync":
		s.ingest().TrackIBKRImport(w, r, "positions", true, s.ingest().SyncPositions)
	case "/api/ibkr/nav/adjusted":
		s.ingest().GetIBKRAdjustedNAV(w, r)
	case "/api/ibkr/nav":
		s.ingest().GetIBKRNAV(w, r)
	case "/api/ibkr/nav/backfill":
		s.ingest().HandleNAVBackfill(w, r)
	case "/api/ibkr/nav/sync":
		s.ingest().TrackIBKRImport(w, r, "nav", true, s.ingest().SyncIBKRNAV)
	case "/api/import/ibkr/backfill":
		s.ingest().HandleTradeBackfill(w, r)
	case "/api/import/ibkr/history":
		s.ingest().GetIBKRImportHistory(w, r)
	case "/api/import/ibkr/sync/status":
		s.ingest().GetIBKRSyncStatus(w, r)
	case "/api/import/ibkr/sync":
		s.ingest().TrackIBKRImport(w, r, "trades", false, s.ingest().SyncIBKR)
	case "/api/import/ibkr":
		if r.Method != http.MethodPost {
			methodNotAllowed(w, http.MethodPost)
			return true
		}
		s.ingest().TrackIBKRImport(w, r, "xml", false, s.ingest().ImportIBKR)
	default:
		return false
	}
	return true
}
