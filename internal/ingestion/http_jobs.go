package ingestion

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

func (s *Service) HandleNAVBackfill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		job, err := s.ReadNAVBackfill(r.Context())
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "无法读取 NAV 回填进度")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, job)
	case http.MethodPost:
		if r.Header.Get("X-IBKR-Import") != "1" {
			httpx.WriteError(w, http.StatusBadRequest, "请通过成交导入页面发起同步")
			return
		}
		job, err := s.startNAVBackfill(r.Context(), false)
		if err != nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, job)
	default:
		httpx.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *Service) HandleTradeBackfill(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		job, err := s.ReadTradeBackfill(r.Context())
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "无法读取历史成交同步进度")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, publicTradeBackfill(job))
	case http.MethodPost:
		if r.Header.Get("X-IBKR-Import") != "1" {
			httpx.WriteError(w, http.StatusBadRequest, "请通过成交导入页面发起同步")
			return
		}
		job, err := s.startTradeBackfill(r.Context(), false)
		if err != nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, err.Error())
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, publicTradeBackfill(job))
	default:
		httpx.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *Service) HandleIBKRRefresh(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	switch r.Method {
	case http.MethodGet:
		job, err := s.ReadIBKRRefresh(r.Context())
		if err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "无法读取增量更新状态")
			return
		}
		httpx.WriteJSON(w, http.StatusOK, job)
	case http.MethodPost:
		if r.Header.Get("X-IBKR-Import") != "1" {
			httpx.WriteError(w, http.StatusBadRequest, "请通过回看页面启动增量更新")
			return
		}
		query := r.URL.Query()
		job, err := s.StartIBKRRefreshSelection(r.Context(), false, query.Get("retry") == "failed", query.Get("run"), query.Get("kind"), downloadIncrementalFlexReport)
		if errors.Is(err, errIBKRRunNotFound) || errors.Is(err, errIBKRRunBusy) || errors.Is(err, ErrIBKRRunNoRetry) {
			httpx.WriteError(w, http.StatusConflict, err.Error())
			return
		}
		if err != nil {
			httpx.WriteError(w, http.StatusServiceUnavailable, "无法启动 IBKR 增量更新")
			return
		}
		httpx.WriteJSON(w, http.StatusAccepted, job)
	default:
		httpx.MethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}

func (s *Service) GetIBKRCoverage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	target := historicalFlexRanges(time.Now())[0].To
	report, err := s.ReadIBKRCoverage(r.Context(), target, ibkrPositionTarget(target, latestCompletedSession()))
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取 IBKR 数据覆盖范围")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, report)
}

func (s *Service) GetIBKRSyncRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	rows, err := s.db.QueryContext(ctx, `SELECT run_id, attempt, kind, started_at, payload
		FROM ibkr_sync_attempts WHERE run_id IN (
			SELECT run_id FROM (SELECT run_id FROM ibkr_sync_attempts GROUP BY run_id ORDER BY MAX(started_at) DESC LIMIT 20) recent
		) ORDER BY started_at DESC, run_id, attempt DESC`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取同步运行记录")
		return
	}
	defer rows.Close()
	runs := []ibkrRunRecord{}
	for rows.Next() {
		var item ibkrRunRecord
		var payload string
		if err := rows.Scan(&item.ID, &item.Attempt, &item.Kind, &item.Started, &payload); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取同步运行记录")
			return
		}
		item.Result = json.RawMessage(payload)
		runs = append(runs, item)
	}
	if rows.Err() != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取同步运行记录")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, runs)
}

func setIBKRDirectRange(r *http.Request, dates calendar.Range) {
	if record, ok := r.Context().Value(ibkrDirectRunKey{}).(func(calendar.Range)); ok {
		record(dates)
	}
}
