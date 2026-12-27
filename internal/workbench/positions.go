package workbench

import (
	"context"
	"errors"
	"net/http"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
	"huikan/internal/positions"
)

type PositionDetails = positions.PositionDetails
type positionReport = positions.Report

func (s *service) positions(ctx context.Context, account, target string) (positionReport, error) {
	report, err := s.queries().Positions(ctx, account, target)
	if !s.member {
		report.Configured = ingestion.ValidatePositionConfig() == nil
	}
	return report, err
}

func (s *service) handlePositions(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	report, err := s.positions(r.Context(), r.URL.Query().Get("account"), latestCompletedSession())
	if errors.Is(err, positions.ErrAccount) {
		writeError(w, 403, err.Error())
		return
	}
	if err != nil {
		writeError(w, 500, "读取日终持仓失败，请重试")
		return
	}
	writeJSON(w, 200, report)
}

func latestCompletedSession() string {
	return calendar.CompletedSession(time.Now())
}
