package workbench

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/ingestion"
)

func TestFlexSyncDownloadsAndDeduplicates(t *testing.T) {
	const report = `<FlexQueryResponse><FlexStatements><FlexStatement accountId="U123"><Trades>
 <Trade currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20240119" strike="100" multiplier="100" putCall="C" tradeID="1" dateTime="20240102;110000" buySell="BUY" openCloseIndicator="O" quantity="1" tradePrice="2" ibCommission="-1"/>
 <Trade currency="USD" levelOfDetail="EXECUTION" assetCategory="OPT" conid="4321" underlyingSymbol="AAPL" expiry="20240119" strike="100" multiplier="100" putCall="C" tradeID="2" dateTime="20240103;110000" buySell="SELL" openCloseIndicator="C" quantity="-1" tradePrice="3" ibCommission="-1"/>
 </Trades></FlexStatement></FlexStatements></FlexQueryResponse>`
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		q := r.URL.Query()
		body := report
		switch calls {
		case 1:
			if r.URL.Path != "/SendRequest" || q.Get("q") != "42" || q.Get("fd") != "20240101" || q.Get("td") != "20240131" {
				t.Fatal("wrong Flex request")
			}
			body = `<FlexStatementResponse><Status>Success</Status><ReferenceCode>43</ReferenceCode></FlexStatementResponse>`
		case 2:
			body = `<FlexStatementResponse><Status>Warn</Status><ErrorCode>1019</ErrorCode></FlexStatementResponse>`
			fallthrough
		case 3:
			if r.URL.Path != "/GetStatement" || q.Get("q") != "43" {
				t.Fatal("wrong report reference")
			}
		default:
			t.Fatal("unexpected poll")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	from, _ := time.Parse(time.DateOnly, "2024-01-01")
	to, _ := time.Parse(time.DateOnly, "2024-01-31")
	xmlReport, err := ingestion.FetchFlexReport(context.Background(), client, "https://example.test/", ingestion.FlexCredentials{Token: "7", QueryID: "42"}, from, to, 0)
	if err != nil || string(xmlReport) != report || calls != 3 {
		t.Fatalf("fetch result: %v, calls %d", err, calls)
	}
	db, err := openDatabase(filepath.Join(t.TempDir(), "trades.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	for attempt := 0; attempt < 2; attempt++ {
		seen := make(map[[2]string]ingestion.Execution)
		fills, skipped, err := ingestion.ParseIBKR(xmlReport, seen)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		app.ingest().FinishIBKRImport(w, httptest.NewRequest("POST", "/", nil), fills, seen, ingestion.ImportResult{Skipped: skipped}, &calendar.Range{From: "2024-01-01", To: "2024-01-31"})
		var result ingestion.ImportResult
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != 200 || result.Imported != 1-attempt || result.Duplicates != attempt {
			t.Fatalf("unexpected import: %s", w.Body.String())
		}
	}
	statusResponse := httptest.NewRecorder()
	app.ingest().GetIBKRSyncStatus(statusResponse, httptest.NewRequest("GET", "/", nil))
	var status ingestion.SyncStatus
	if err := json.Unmarshal(statusResponse.Body.Bytes(), &status); err != nil ||
		statusResponse.Code != 200 || status.SyncedAt.IsZero() ||
		status.Range.From != "2024-01-01" || status.Range.To != "2024-01-31" ||
		status.Result.Duplicates != 1 || status.Result.Imported != 0 {
		t.Fatalf("unexpected persisted sync status: %s", statusResponse.Body.String())
	}

	seen := make(map[[2]string]ingestion.Execution)
	fills, skipped, err := ingestion.ParseIBKR(xmlReport, seen)
	if err != nil {
		t.Fatal(err)
	}
	upload := httptest.NewRecorder()
	app.ingest().FinishIBKRImport(upload, httptest.NewRequest("POST", "/", nil), fills, seen, ingestion.ImportResult{Skipped: skipped}, nil)
	historyResponse := httptest.NewRecorder()
	app.ingest().GetIBKRImportHistory(historyResponse, httptest.NewRequest("GET", "/", nil))
	var history []ingestion.SyncStatus
	if err := json.Unmarshal(historyResponse.Body.Bytes(), &history); err != nil ||
		upload.Code != 200 || historyResponse.Code != 200 || len(history) != 3 ||
		history[0].Range != nil || history[0].Result.Duplicates != 1 ||
		history[1].Range == nil || len(history[1].Result.WrittenClosings) != 0 ||
		history[2].Result.Imported != 1 || len(history[2].Result.WrittenClosings) != 1 {
		t.Fatalf("unexpected import history: %s", historyResponse.Body.String())
	}

}
