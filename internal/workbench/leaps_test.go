package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"huikan/internal/leaps"
)

func TestLEAPSImportAndResearchAPI(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	app := &service{db: db}
	send := func(path, body string, importCSV bool) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		if importCSV {
			request.Header.Set("X-LEAPS-Import", "1")
		}
		recorder := httptest.NewRecorder()
		app.handleAPI(recorder, request)
		return recorder
	}
	const researchPath = "/api/leaps/research"
	const importPath = "/api/leaps/import"
	read := func(body string) leapsReport {
		t.Helper()
		response := send(researchPath, body, false)
		if response.Code != http.StatusOK {
			t.Fatalf("research returned %d: %s", response.Code, response.Body.String())
		}
		var result leapsReport
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	empty := read(`{"localOnly":true}`)
	if empty.Current != nil || len(empty.Groups[0].Samples) != 0 || empty.Groups[0].Stats[0].Median != nil {
		t.Fatal("empty research must not contain fabricated prices or statistics")
	}
	if response := send(importPath, "date,close\n2000-01-03,101\n2000-01-15,100\n", true); response.Code != http.StatusBadRequest {
		t.Fatalf("accepted malformed file: %d", response.Code)
	}
	if result := read(`{"localOnly":true}`); result.Data.CloseCount != 0 {
		t.Fatal("partially imported a rejected file")
	}
	var csv strings.Builder
	csv.WriteString("date,close,vix\n")
	days := leaps.Align(nil, leaps.ReferenceStart, leaps.ReferenceEnd)
	for i, day := range days {
		price := 100.0
		if i >= 253 {
			price = 95 + float64((i-253)%30)/5
		}
		fmt.Fprintf(&csv, "%s,%.2f,\n", day.Date, price)
	}
	if response := send(importPath, csv.String(), true); response.Code != http.StatusOK {
		t.Fatalf("import status: %d %s", response.Code, response.Body.String())
	}
	for range 2 {
		if response := send(importPath, "date,vix\n2025-12-31,30\n", true); response.Code != http.StatusOK {
			t.Fatalf("VIX import status: %d %s", response.Code, response.Body.String())
		}
	}
	result := read(`{"localOnly":true,"coverageGroup":"all","options":{"spot":600,"asOf":"2025-12-31T22:00:00Z","mode":"ask","expirySpot":648},
	  "quotes":[{"strike":540,"expiration":"2027-01-15","multiplier":100,"bid":106,"ask":108}]}`)
	if result.Data.CloseCount != len(days) || result.Data.VIXCount != 1 ||
		result.Current == nil || result.Current.Date != "2025-12-31" || result.Current.Close == nil || *result.Current.VIX != 30 ||
		result.Groups[0].Stats[2].Count != 6034 || result.Groups[0].Samples[6033].Date != "2024-12-26" {
		t.Fatal("reference calculation did not use persisted source data and coverage")
	}
	if len(result.Options) != 1 || *result.Options[0].Breakeven != 648 || *result.Options[0].ExpiryPnL != 0 ||
		result.Options[0].Count != result.Groups[0].Stats[2].Count || result.Options[0].Overlap != 0 {
		t.Fatalf("option comparison did not use selected year scenarios: %+v", result.Options)
	}
	custom := read(`{"localOnly":true,"mode":"custom","from":"2001-01-02","to":"2001-01-05"}`)
	if custom.Groups[0].Stats[0].Count != 4 || custom.Groups[0].Samples[0].Date != "2001-01-02" ||
		custom.Groups[0].Samples[0].EntryDate != "2001-01-03" {
		t.Fatalf("custom signal range was not applied: %+v", custom.Groups[0].Samples)
	}
	result.Settings.Cooldown = -1
	body, _ := json.Marshal(leapsRequest{LocalOnly: true, Settings: &result.Settings})
	if response := send(researchPath, string(body), false); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid threshold accepted: %d", response.Code)
	}
}
