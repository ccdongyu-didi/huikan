package workbench

import (
	"database/sql"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"testing"
)

func TestHandlerRecovery(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Exec(`INSERT INTO ibkr_sync_attempts VALUES ('run',1,'xml','2026-01-02','{"status":"running"}')`); err != nil {
		t.Fatal(err)
	}
	connect := func(string) (*sql.DB, error) { t.Fatal("unexpected member startup"); return nil, nil }
	origin, _ := url.Parse("http://localhost")
	for i := 0; i < 2; i++ {
		h, closeMembers, err := NewHandler(origin, nil, db, nil, connect)
		if err != nil {
			t.Fatal(err)
		}
		var status string
		if err = db.QueryRow(`SELECT json_extract(payload,'$.status') FROM ibkr_sync_attempts WHERE run_id='run'`).Scan(&status); err != nil || status != "paused" {
			t.Fatal(status, err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "http://localhost/api/ibkr/runs", nil))
		if w.Code != 401 {
			t.Fatal("unguarded ingestion route", w.Code)
		}
		closeMembers()
	}
	db.Close()
	if h, _, err := NewHandler(origin, nil, db, nil, connect); err == nil || h != nil {
		t.Fatal("served after failed recovery")
	}
}
