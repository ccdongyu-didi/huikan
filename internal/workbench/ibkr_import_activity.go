package workbench

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"time"
)

const ibkrImportActivitySchema = `CREATE TABLE IF NOT EXISTS ibkr_import_activity (
	id INTEGER PRIMARY KEY,
	kind TEXT NOT NULL,
	outcome TEXT NOT NULL,
	occurred_at TEXT NOT NULL,
	detail TEXT NOT NULL
)`

type ibkrImportActivity struct {
	Kind       string `json:"kind"`
	Outcome    string `json:"outcome"`
	OccurredAt string `json:"occurredAt"`
	Detail     string `json:"detail"`
}

func (s *service) recordIBKRActivity(ctx context.Context, kind, outcome, detail string) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	_, err := s.db.ExecContext(ctx, `INSERT INTO ibkr_import_activity (kind, outcome, occurred_at, detail) VALUES (?, ?, ?, ?)`,
		kind, outcome, time.Now().UTC().Format(time.RFC3339Nano), detail)
	if err != nil {
		log.Printf("record IBKR import activity: %v", err)
	}
}

func (s *service) getIBKRImportActivity(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	rows, err := s.db.QueryContext(r.Context(), `SELECT kind, outcome, occurred_at, detail
		FROM ibkr_import_activity ORDER BY id DESC LIMIT 20`)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "暂时无法读取导入活动")
		return
	}
	defer rows.Close()
	activity := make([]ibkrImportActivity, 0, 20)
	for rows.Next() {
		var item ibkrImportActivity
		if err := rows.Scan(&item.Kind, &item.Outcome, &item.OccurredAt, &item.Detail); err != nil {
			writeError(w, http.StatusInternalServerError, "暂时无法读取导入活动")
			return
		}
		activity = append(activity, item)
	}
	if rows.Err() != nil {
		writeError(w, http.StatusInternalServerError, "暂时无法读取导入活动")
		return
	}
	writeJSON(w, http.StatusOK, activity)
}

type ibkrActivityResponse struct {
	http.ResponseWriter
	status int
	detail string
}

func (w *ibkrActivityResponse) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *ibkrActivityResponse) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (w *ibkrActivityResponse) Write(data []byte) (int, error) {
	if w.status >= 400 && len(data) <= 4096 {
		var response apiError
		if json.Unmarshal(data, &response) == nil {
			w.detail = response.Error
		}
	}
	return w.ResponseWriter.Write(data)
}

// Detailed successful trade batches are already recorded by the trade transaction.
func (s *service) trackIBKRImport(w http.ResponseWriter, r *http.Request, kind string, trackSuccess bool, run http.HandlerFunc) {
	if r.Method != http.MethodPost || r.Header.Get("X-IBKR-Import") != "1" || r.Header.Get("X-IBKR-Preview") == "1" {
		run(w, r)
		return
	}
	response := &ibkrActivityResponse{ResponseWriter: w, status: http.StatusOK}
	run(response, r)
	if response.status >= 400 {
		s.recordIBKRActivity(r.Context(), kind, "failed", response.detail)
	} else if trackSuccess {
		s.recordIBKRActivity(r.Context(), kind, "completed", "")
	}
}
