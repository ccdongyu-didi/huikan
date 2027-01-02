package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
)

func TestPMCCSyncExplainsMissingQueryWithoutContactingBroker(t *testing.T) {
	t.Setenv("HUIKAN_PMCC", "1")
	t.Setenv("IBKR_FLEX_POSITIONS_QUERY_ID", "你的持仓报表QueryID")
	db, err := openDatabase(filepath.Join(t.TempDir(), "pmcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := newAdminService(db)

	w := serveAPI(t, app, http.MethodGet, "/api/pmcc", "")
	var status struct {
		PositionSyncConfigured bool   `json:"positionSyncConfigured"`
		PositionSyncIssue      string `json:"positionSyncIssue"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil || w.Code != http.StatusOK ||
		status.PositionSyncConfigured || !strings.Contains(status.PositionSyncIssue, "旧连接格式无效") {
		t.Fatalf("wrong PMCC configuration diagnostic: %+v", status)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/pmcc/positions/sync", strings.NewReader("{}"))
	req.Header.Set("X-IBKR-Import", "1")
	response := httptest.NewRecorder()
	app.handleAPI(response, req)
	if response.Code != http.StatusServiceUnavailable || !strings.Contains(response.Body.String(), status.PositionSyncIssue) {
		t.Fatalf("expected actionable local error, got %d %s", response.Code, response.Body.String())
	}

	for _, raw := range []string{`"0123"`, `123`} {
		if _, err := ingestion.ParsePositionQueryID(json.RawMessage(raw)); err != nil {
			t.Fatalf("valid Query ID not recognized: %s", err)
		}
	}
}

func TestPMCCSyncPreservesActualSnapshotDateWhenLatestIsUnavailable(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "pmcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := newAdminService(db)
	target := "2026-12-14"
	var requests []string
	fetch := func(_ context.Context, _ ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		date := to.Format(time.DateOnly)
		requests = append(requests, date)
		if !from.Equal(to) {
			t.Fatal("expected one trading day per request")
		}
		if date == target {
			return nil, ingestion.ErrFlexUnavailable
		}
		if date != "2026-12-11" {
			t.Fatalf("fallback must skip the weekend: %s", date)
		}
		report := `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" toDate="20261211"><OpenPositions/></FlexStatement></FlexStatements></FlexQueryResponse>`
		return []byte(report), nil
	}
	result, err := app.ingest().FetchPositions(context.Background(), ingestion.FlexCredentials{Token: "7", QueryID: "42"}, calendar.Range{From: target, To: target}, true, fetch)
	if err != nil || result.Date != "2026-12-11" || result.Target != target || result.Snapshots != 1 || len(requests) != 2 {
		t.Fatalf("incorrect fallback result: %+v, requests=%v, err=%v", result, requests, err)
	}
	var savedDate string
	if err := db.QueryRow(`SELECT report_date FROM pmcc_position_days WHERE account = 'U123'`).Scan(&savedDate); err != nil || savedDate != result.Date {
		t.Fatalf("incorrect stored date: %q, %v", savedDate, err)
	}

	calls := 0
	wrongQuery := errors.New("IBKR Flex Query ID 无效")
	fail := func(context.Context, ingestion.FlexCredentials, time.Time, time.Time) ([]byte, error) {
		calls++
		return nil, wrongQuery
	}
	if _, err := app.ingest().FetchPositions(context.Background(), ingestion.FlexCredentials{Token: "7", QueryID: "42"}, calendar.Range{From: target, To: target}, true, fail); !errors.Is(err, wrongQuery) || calls != 1 {
		t.Fatalf("non-date failures must not be retried on other dates: %v", err)
	}
}

func TestPMCCPositionStageRunsWithLatestTradingDay(t *testing.T) {
	t.Setenv("IBKR_FLEX_POSITIONS_QUERY_ID", "42")
	t.Setenv("IBKR_FLEX_TOKEN", "7")
	db, err := openDatabase(filepath.Join(t.TempDir(), "pmcc.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := newAdminService(db)
	job := &ingestion.Refresh{Status: "running", Target: "2026-11-29", Stages: []ingestion.RefreshStage{
		{Kind: "trades", Status: "done"},
		{Kind: "positions", Status: "pending"},
	}}
	fetch := func(_ context.Context, cfg ingestion.FlexCredentials, from, to time.Time) ([]byte, error) {
		date := to.Format(time.DateOnly)
		if !from.Equal(to) || cfg.QueryID != "42" || date != "2026-11-27" {
			t.Fatalf("wrong position stage request: %s", date)
		}
		return []byte(fmt.Sprintf(`<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123" toDate="%s"><OpenPositions/></FlexStatement></FlexStatements></FlexQueryResponse>`, date)), nil
	}
	app.ingest().RunIBKRRefresh(job, fetch)
	if job.Status != "completed" || job.Stages[1].Status != "done" || job.Stages[1].Through != "2026-11-27" || job.Stages[1].Count != 1 {
		t.Fatalf("unexpected position stage result: %+v", job)
	}
}
