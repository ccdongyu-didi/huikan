package workbench

import (
	"errors"
	"log"
	"net/http"

	"huikan/internal/query"
	"huikan/internal/risk"
)

type riskAccount = risk.Account
type riskDataGap = risk.DataGap
type riskReport = query.RiskReport

func (s *service) handleRisk(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	report, err := s.loadRisk(r, latestCompletedSession())
	if errors.Is(err, query.ErrAccount) {
		writeError(w, 403, err.Error())
		return
	}
	if err != nil {
		log.Printf("read risk workspace: %v", err)
		writeError(w, http.StatusInternalServerError, "暂时无法读取风险数据")
		return
	}
	writeJSON(w, http.StatusOK, report)
}

func (s *service) loadRisk(r *http.Request, target string) (riskReport, error) {
	v := r.URL.Query()
	return s.queries().Risk(r.Context(), v.Get("account"), v.Get("currency"), target)
}
