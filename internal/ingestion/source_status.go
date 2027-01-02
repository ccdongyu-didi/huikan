package ingestion

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"huikan/internal/httpx"
)

type ibkrSourceStatus struct {
	Configured bool   `json:"configured"`
	Through    string `json:"through,omitempty"`
	Requested  bool   `json:"requested,omitempty"`
}

func (s *Service) GetIBKRSourceStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	snap := s.currentFlex(ctx)
	tradeConfig := snap.credentials("trades")
	navConfig := snap.credentials("nav")
	cashConfig := snap.credentials("cash")
	trades := ibkrSourceStatus{Configured: flexConfigured(tradeConfig)}
	nav := ibkrSourceStatus{Configured: flexConfigured(navConfig)}
	cash := ibkrSourceStatus{Configured: flexConfigured(cashConfig)}
	positions := ibkrSourceStatus{Configured: flexConfigured(snap.credentials("positions"))}
	job, err := s.ReadTradeBackfill(ctx)
	if err == nil && job != nil && job.ConfigKey == flexTradeKey(tradeConfig) {
		for _, windows := range tradeArchiveCoverage(job) {
			last := windows[len(windows)-1].Dates.To
			if trades.Through == "" || last < trades.Through {
				trades.Through = last
			}
		}
	}
	if err == nil && trades.Through == "" {
		var payload string
		readErr := s.db.QueryRowContext(ctx, `SELECT payload FROM ibkr_sync_status WHERE id=1`).Scan(&payload)
		if readErr == nil {
			var previous SyncStatus
			err = json.Unmarshal([]byte(payload), &previous)
			if err == nil && previous.Range != nil {
				trades.Through, trades.Requested = previous.Range.To, true
			}
		} else if !errors.Is(readErr, sql.ErrNoRows) {
			err = readErr
		}
	}
	if err == nil {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
			SELECT MAX(report_date) AS latest FROM ibkr_daily_nav GROUP BY account, currency) AS coverage`).Scan(&nav.Through)
	}
	if err == nil {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
			SELECT MAX(last_day) AS latest FROM ibkr_cash_flow_periods GROUP BY account, currency) AS coverage`).Scan(&cash.Through)
	}
	if err == nil {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
 SELECT MAX(report_date) AS latest FROM pmcc_position_days GROUP BY account) AS coverage`).Scan(&positions.Through)
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取 IBKR 数据覆盖范围")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"target": historicalFlexRanges(time.Now())[0].To,
		"trades": trades, "nav": nav, "cash": cash, "positions": positions,
	})
}
