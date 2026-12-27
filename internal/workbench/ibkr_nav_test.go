package workbench

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	accounts "huikan/internal/account"
	"huikan/internal/calendar"
	"huikan/internal/ingestion"
)

func TestIBKRNAVSnapshots(t *testing.T) {
	const report = `<FlexQueryResponse><FlexStatements>
	  <FlexStatement accountId="U1"><AccountInformation currency="USD"/>
	    <EquitySummaryInBase>
	      <EquitySummaryByReportDateInBase reportDate="20251230" total="10000"/>
	      <EquitySummaryByReportDateInBase reportDate="20260103" total="15010"/>
	      <EquitySummaryByReportDateInBase reportDate="20251231" total="10005.42"/>
	      <EquitySummaryByReportDateInBase reportDate="2026-01-02" total="15005.42"/>
	      <EquitySummaryByReportDateInBase reportDate="2026-01-02" total="15005.42"/>
	      <EquitySummaryByReportDateInBase reportDate="2026-01-02" model="Growth" total="9000"/>
	    </EquitySummaryInBase>
	  </FlexStatement>
	  <FlexStatement accountId="U2"><EquitySummaryInBase>
	    <EquitySummaryByReportDateInBase reportDate="2026-01-02" currency="EUR" total="0"/>
	  </EquitySummaryInBase></FlexStatement>
	</FlexStatements></FlexQueryResponse>`
	dates := calendar.Range{From: "2025-12-31", To: "2026-01-02"}
	points, outsideRange, err := ingestion.ParseIBKRNAV([]byte(report), dates, "")
	if err != nil || outsideRange != 2 || len(points) != 3 || points[0].Currency != "USD" || points[1].NAV != 15005.42 ||
		points[2].Currency != "EUR" || points[2].NAV != 0 {
		t.Fatalf("unexpected NAV parse: %+v, %v", points, err)
	}
	for _, input := range []string{
		strings.Replace(report, "15005.42", "15004", 1),
		strings.Replace(report, "10005.42", "NaN", 1),
	} {
		if _, _, err := ingestion.ParseIBKRNAV([]byte(input), dates, ""); err == nil {
			t.Fatal("invalid snapshot accepted")
		}
	}
	if _, _, err := ingestion.ParseIBKRNAV([]byte(report), calendar.Range{From: "2026-02-01", To: "2026-02-02"}, ""); err == nil || !strings.Contains(err.Error(), "没有所选区间") {
		t.Fatalf("unexpected empty range result: %v", err)
	}
	db, err := openDatabase(filepath.Join(t.TempDir(), "nav.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	r := httptest.NewRequest("POST", "/", nil)
	if err := accounts.SaveNAV(r.Context(), app.db, points); err != nil {
		t.Fatal(err)
	}
	points[1].NAV = 15007
	if err := accounts.SaveNAV(r.Context(), app.db, points[1:2]); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	app.ingest().GetIBKRNAV(w, httptest.NewRequest("GET", "/", nil))
	var stored []accounts.NAVPoint
	if err := json.Unmarshal(w.Body.Bytes(), &stored); err != nil || w.Code != 200 ||
		len(stored) != 3 || stored[1].NAV != 15007 || stored[1].Date != "2026-01-02" {
		t.Fatalf("unexpected NAV persisted result: %s", w.Body.String())
	}
}
