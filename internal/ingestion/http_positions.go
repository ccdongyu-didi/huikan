package ingestion

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

func (s *Service) SyncPositions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.MethodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-IBKR-Import") != "1" {
		httpx.WriteError(w, http.StatusBadRequest, "请通过 PMCC 工作台同步持仓")
		return
	}
	config, configErr := loadPositionConfig()
	if configErr != nil {
		httpx.WriteError(w, http.StatusServiceUnavailable, configErr.Error())
		return
	}
	latest := latestCompletedSession()
	defaultRange := calendar.Range{From: latest, To: latest}
	dates, err := decodeFlexSyncRange(w, r, defaultRange)
	if err != nil || dates.To > latest {
		httpx.WriteError(w, http.StatusBadRequest, "请选择有效且已收盘的持仓报表日期")
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		httpx.WriteError(w, http.StatusInternalServerError, "无法启动 IBKR 持仓同步")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	result, err := s.FetchPositions(ctx, config, dates, dates == defaultRange, downloadIncrementalFlexReport)
	if err != nil {
		status := http.StatusBadGateway
		if errors.Is(err, errPositionSave) {
			status = http.StatusInternalServerError
		} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			status = http.StatusGatewayTimeout
		}
		httpx.WriteError(w, status, err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

func (s *Service) ImportPositions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpx.MethodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-PMCC") != "1" {
		httpx.WriteError(w, http.StatusBadRequest, "请通过 PMCC 工作台上传")
		return
	}
	report, err := io.ReadAll(http.MaxBytesReader(w, r.Body, UploadLimit))
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, "无法读取报表或文件超过 20 MiB")
		return
	}
	snapshots, events, err := ParsePositionReport(report, calendar.Range{}, latestCompletedSession())
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.SavePositionReport(r.Context(), snapshots, events); err != nil {
		log.Printf("save PMCC positions: %v", err)
		httpx.WriteError(w, http.StatusInternalServerError, "持仓或结算保存失败")
		return
	}
	var first, last string
	for _, snapshot := range snapshots {
		if first == "" || snapshot.Date < first {
			first = snapshot.Date
		}
		last = max(last, snapshot.Date)
	}
	snapshotDate := last
	for _, event := range events {
		if first == "" || event.Date < first {
			first = event.Date
		}
		last = max(last, event.Date)
	}
	if first != "" {
		setIBKRDirectRange(r, calendar.Range{From: first, To: last})
	}
	httpx.WriteJSON(w, http.StatusOK, PositionSyncResult{Snapshots: len(snapshots), Settlements: len(events), Date: snapshotDate})
}
