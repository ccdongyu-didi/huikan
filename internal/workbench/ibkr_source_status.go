package workbench

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

type ibkrSourceStatus struct {
	Configured bool   `json:"configured"`
	Through    string `json:"through,omitempty"`
	Requested  bool   `json:"requested,omitempty"`
}

func (s *service) getIBKRSourceStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	tradeConfig := loadFlexCredentials()
	navConfig, _ := loadNAVConfig()
	cashConfig, _ := loadCashFlowConfig()
	configured := func(config flexCredentials) bool {
		return flexDigits.MatchString(config.Token) && flexDigits.MatchString(config.QueryID)
	}
	trades := ibkrSourceStatus{Configured: configured(tradeConfig)}
	nav := ibkrSourceStatus{Configured: configured(navConfig)}
	cash := ibkrSourceStatus{Configured: configured(cashConfig)}
	job, err := s.readTradeBackfill(ctx)
	if err == nil && job != nil && job.key == flexTradeKey(tradeConfig) {
		for _, windows := range tradeArchiveCoverage(job) {
			last := windows[len(windows)-1].dates.To
			if trades.Through == "" || last < trades.Through {
				trades.Through = last
			}
		}
	}
	if err == nil && trades.Through == "" {
		var payload string
		readErr := s.db.QueryRowContext(ctx, `SELECT payload FROM ibkr_sync_status WHERE id=1`).Scan(&payload)
		if readErr == nil {
			var previous ibkrSyncStatus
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
			SELECT MAX(report_date) AS latest FROM ibkr_daily_nav GROUP BY account, currency)`).Scan(&nav.Through)
	}
	if err == nil {
		err = s.db.QueryRowContext(ctx, `SELECT COALESCE(MIN(latest), '') FROM (
			SELECT MAX(last_day) AS latest FROM ibkr_cash_flow_periods GROUP BY account, currency)`).Scan(&cash.Through)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "暂时无法读取 IBKR 数据覆盖范围")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"target": historicalFlexRanges(time.Now())[0].To,
		"trades": trades, "nav": nav, "cash": cash,
	})
}
