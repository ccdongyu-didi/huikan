package ingestion

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

type ImportActivity struct {
	Kind       string `json:"kind"`
	Outcome    string `json:"outcome"`
	OccurredAt string `json:"occurredAt"`
	Detail     string `json:"detail"`
}

func (s *Service) RecordIBKRActivity(ctx context.Context, kind, outcome, detail string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `INSERT INTO ibkr_import_activity (kind, outcome, occurred_at, detail) VALUES (?, ?, ?, ?)`,
		kind, outcome, time.Now().UTC().Format(time.RFC3339Nano), detail)
	if err != nil {
		log.Printf("record IBKR import activity: %v", err)
	}
}

func (s *Service) GetIBKRImportActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		httpx.MethodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := s.db.QueryContext(r.Context(), `SELECT kind, outcome, occurred_at, detail
		FROM ibkr_import_activity ORDER BY id DESC LIMIT 20`)
	if err != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取导入活动")
		return
	}
	defer rows.Close()
	activity := make([]ImportActivity, 0, 20)
	for rows.Next() {
		var item ImportActivity
		if err := rows.Scan(&item.Kind, &item.Outcome, &item.OccurredAt, &item.Detail); err != nil {
			httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取导入活动")
			return
		}
		activity = append(activity, item)
	}
	if rows.Err() != nil {
		httpx.WriteError(w, http.StatusInternalServerError, "暂时无法读取导入活动")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, activity)
}

type ibkrActivityResponse struct {
	http.ResponseWriter
	status int
	detail string
	body   json.RawMessage
}

func (w *ibkrActivityResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *ibkrActivityResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *ibkrActivityResponse) Write(data []byte) (int, error) {
	if w.status >= 400 && len(data) <= 4096 {
		var response httpx.ErrorResponse
		if json.Unmarshal(data, &response) == nil {
			w.detail = response.Error
		}
	}
	if w.status < 400 && len(data) <= 32768 && json.Valid(data) {
		w.body = append(json.RawMessage(nil), data...)
	}
	return w.ResponseWriter.Write(data)
}

// Detailed successful trade batches are already recorded by the trade transaction.
func (s *Service) TrackIBKRImport(w http.ResponseWriter, r *http.Request, kind string, trackSuccess bool, run http.HandlerFunc) {
	authorized := r.Header.Get("X-IBKR-Import") == "1"
	if kind == "positions-xml" {
		authorized = r.Header.Get("X-PMCC") == "1"
	}
	if r.Method != http.MethodPost || !authorized || r.Header.Get("X-IBKR-Preview") == "1" {
		run(w, r)
		return
	}
	response := &ibkrActivityResponse{ResponseWriter: w, status: http.StatusOK}
	var ref RunRef
	ref.Begin()
	result := &ibkrDirectRun{Status: "running"}
	ctx := context.WithoutCancel(r.Context())
	s.recordIBKRDirectRun(ctx, ref, kind, result)
	lockKind := kind
	switch kind {
	case "xml":
		lockKind = "trades"
	case "positions-xml":
		lockKind = "positions"
	}
	release, err := s.lockIBKRReport(lockKind)
	if err != nil {
		httpx.WriteError(response, http.StatusConflict, err.Error())
	} else {
		defer release()
		setRange := func(dates calendar.Range) {
			result.Range = &dates
			s.recordIBKRDirectRun(ctx, ref, kind, result)
		}
		run(response, r.WithContext(context.WithValue(r.Context(), ibkrDirectRunKey{}, setRange)))
	}
	result.Status, result.Result = "completed", response.body
	if response.status >= 400 {
		result.Status, result.Error = "failed", response.detail
	} else if kind == "positions" || kind == "positions-xml" {
		var snapshot PositionSyncResult
		if json.Unmarshal(response.body, &snapshot) == nil {
			result.Through = snapshot.Date
			if snapshot.Target != "" && snapshot.Date < snapshot.Target {
				result.Status, result.Error = "partial", "尚未收到目标日持仓快照"
			}
		}
	} else {
		var coverage struct {
			Through string `json:"through"`
		}
		if json.Unmarshal(response.body, &coverage) == nil {
			result.Through = coverage.Through
		}
	}
	s.recordIBKRDirectRun(ctx, ref, kind, result)
	if response.status >= 400 {
		s.RecordIBKRActivity(r.Context(), kind, "failed", response.detail)
	} else if trackSuccess {
		s.RecordIBKRActivity(r.Context(), kind, "completed", "")
	}
}
