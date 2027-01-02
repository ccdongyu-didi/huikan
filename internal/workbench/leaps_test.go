package workbench

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"huikan/internal/market"
	"huikan/internal/strategy/leaps"
)

func TestLEAPSFallbackUsesRawClosesForMissingCompletedSessions(t *testing.T) {
	key := market.NewRange("SPY", "2026-01-02", "2026-01-06")
	stamp := func(date string) int64 {
		day, err := time.Parse(time.DateOnly, date)
		if err != nil {
			t.Fatal(err)
		}
		return day.Add(14*time.Hour + 30*time.Minute).Unix()
	}
	payload := fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},
		"timestamp":[%d,%d,%d,%d,%d],"indicators":{"quote":[{"close":[100,101,102,null,104]}],"adjclose":[{"adjclose":[80,81,82,83,84]}]}}]}}`,
		stamp("2026-01-02"), stamp("2026-01-03"), stamp("2026-01-05"), stamp("2026-01-06"), stamp("2026-01-07"))
	candles, err := market.ReadYahooFallbackCloses(strings.NewReader(payload), key)
	if err != nil || len(candles) != 2 {
		t.Fatalf("expected two usable daily quotes, got %v, %v", candles, err)
	}
	local := 99.0
	days := map[string]leaps.Day{key.From: {Date: key.From, Close: &local}}
	sources := map[string]string{key.From: "本地 CSV"}
	origins := map[string]market.Origin{}
	for _, row := range candles {
		origins[row.Date] = market.Origin{Source: "Yahoo Finance"}
	}
	mergeLEAPSCloses(days, sources, market.Series{Candles: candles, Coverage: market.Coverage{ByDate: origins}}, key.To)
	if *days[key.From].Close != local || sources[key.From] != "本地 CSV" ||
		*days["2026-01-05"].Close != 102 || sources["2026-01-05"] != "Yahoo Finance" || len(days) != 2 {
		t.Fatalf("backup source must only fill gaps with raw completed prices: %v, %v", days, sources)
	}
}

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

func TestSignalHistoryTwoYearsOffline(t *testing.T) {
	db, err := openDatabase(filepath.Join(t.TempDir(), "signals.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &service{db: db}
	read := func() leapsReport {
		t.Helper()
		w := httptest.NewRecorder()
		s.handleLEAPSResearch(w, httptest.NewRequest("POST", "/api/leaps/research", strings.NewReader(`{"mode":"twoYears","offline":true}`)))
		var report leapsReport
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Current == nil {
			t.Fatal(w.Code, w.Body.String()[:min(w.Body.Len(), 200)])
		}
		return report
	}
	a := read()
	end, _ := time.Parse(time.DateOnly, a.To)
	if a.From != end.AddDate(-2, 0, 1).Format(time.DateOnly) || a.To != a.BuiltinThrough || a.Data.Sessions < 490 || a.Data.CloseCount != a.Data.Sessions || a.Data.VIXCount != a.Data.Sessions || a.Series[0].Trend == nil || a.Series[0].Date < a.From {
		t.Fatalf("unexpected coverage %s to %s: %+v", a.From, a.To, a.Data)
	}
	for _, stat := range a.Groups[0].Stats {
		if stat.Count != a.Data.Sessions-stat.Days-1 {
			t.Fatalf("window %d got %d", stat.Days, stat.Count)
		}
	}
	if rows, err := market.ReadDays(context.Background(), s.db, a.To); err != nil || len(rows) != 0 {
		t.Fatal("bundled data leaked into local CSV")
	}
	if _, err := db.Exec("INSERT INTO leaps_daily(date,close) VALUES(?,123.45)", a.To); err != nil {
		t.Fatal(err)
	}
	b := read()
	if b.CurrentSource != "本地 CSV" || *b.Current.Close != 123.45 || b.Current.VIX == nil {
		t.Fatal("import priority or VIX fill failed")
	}
}
