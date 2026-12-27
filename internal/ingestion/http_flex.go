package ingestion

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

func (s *Service) GetIBKRImportHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := s.db.QueryContext(r.Context(), `SELECT payload FROM ibkr_import_history ORDER BY id DESC LIMIT 20`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "无法读取导入记录")
		return
	}
	defer rows.Close()
	history := make([]json.RawMessage, 0, 20)
	for rows.Next() {
		var payload string
		if err := rows.Scan(&payload); err != nil || !json.Valid([]byte(payload)) {
			httpx.WriteError(w, http.StatusInternalServerError, "无法读取导入记录")
			return
		}
		history = append(history, json.RawMessage(payload))
	}
	if rows.Err() != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "无法读取导入记录")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, history)
}

func (s *Service) GetIBKRSyncStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	var payload string
	err := s.db.QueryRowContext(r.Context(), `SELECT payload FROM ibkr_sync_status WHERE id = 1`).Scan(&payload)
	if errors.Is(err, sql.ErrNoRows) {
		httpx.WriteJSON(w, http.StatusOK, nil)
		return
	}
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "无法读取 IBKR 同步状态")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, json.RawMessage(payload))
}

func (s *Service) SyncIBKR(w http.ResponseWriter, r *http.Request) {
	s.withFlexReport(w, r, loadFlexCredentials(), "请先在本机配置 IBKR Flex Token 和 Query ID，见 README", s.importFlexTrades)
}

func (s *Service) withFlexReport(w http.ResponseWriter, r *http.Request, config FlexCredentials, configError string, consume func(http.ResponseWriter, *http.Request, []byte, calendar.Range)) {
	if r.Method != http.MethodPost {
		httpx.MethodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-IBKR-Import") != "1" {
		httpx.WriteError(w, http.StatusBadRequest, "请通过成交导入页面同步 IBKR")
		return
	}
	dates, err := decodeFlexSyncRange(w, r, calendar.Range{})
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	from, _ := time.Parse(time.DateOnly, dates.From)
	to, _ := time.Parse(time.DateOnly, dates.To)
	if !flexDigits.MatchString(config.Token) || !flexDigits.MatchString(config.QueryID) {
		httpx.WriteError(w, http.StatusServiceUnavailable, configError)
		return
	}
	if err := http.NewResponseController(w).SetWriteDeadline(time.Now().Add(60 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		httpx.WriteError(w, http.StatusInternalServerError, "无法启动 IBKR 同步")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()
	report, err := downloadFlexReport(ctx, config, from, to)
	if err != nil {
		status := http.StatusBadGateway
		if ctx.Err() == context.DeadlineExceeded {
			status = http.StatusGatewayTimeout
		}
		httpx.WriteError(w, status, err.Error())
		return
	}
	consume(w, r.WithContext(ctx), report, dates)
}

// An omitted range can use a caller-provided default. Explicit ranges are always validated.
func decodeFlexSyncRange(w http.ResponseWriter, r *http.Request, fallback calendar.Range) (calendar.Range, error) {
	var dates calendar.Range
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048))
	decoder.DisallowUnknownFields()
	var extra any
	err := decoder.Decode(&dates)
	allowDefault := fallback.From != "" && fallback.To != ""
	if !(allowDefault && errors.Is(err, io.EOF)) &&
		(err != nil || !errors.Is(decoder.Decode(&extra), io.EOF)) {
		return calendar.Range{}, errors.New("同步日期格式无效")
	}
	if allowDefault && dates.From == "" && dates.To == "" {
		setIBKRDirectRange(r, fallback)
		return fallback, nil
	}
	from, fromErr := time.Parse(time.DateOnly, dates.From)
	to, toErr := time.Parse(time.DateOnly, dates.To)
	if fromErr != nil || toErr != nil || from.After(to) || to.Sub(from) > 364*24*time.Hour {
		return calendar.Range{}, errors.New("请选择有效起止日期，单次最多同步 365 天")
	}
	setIBKRDirectRange(r, dates)
	return dates, nil
}

func (s *Service) importFlexTrades(w http.ResponseWriter, r *http.Request, report []byte, dates calendar.Range) {
	seen := make(map[[2]string]Execution)
	fills, skipped, err := ParseIBKR(report, seen)
	if err != nil {
		httpx.WriteError(w, http.StatusBadRequest, err.Error())
		return
	}
	for _, fill := range fills {
		if fill.Item.Date < dates.From || fill.Item.Date > dates.To {
			httpx.WriteError(w, http.StatusBadGateway, "IBKR 报表包含请求区间外的成交，请核对 Flex Query 日期设置")
			return
		}
	}
	s.FinishIBKRImport(w, r, fills, seen, ImportResult{Skipped: skipped}, &dates)
}
