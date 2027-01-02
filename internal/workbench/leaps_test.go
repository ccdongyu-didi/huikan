package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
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
	if candles[0].Close != 100 || candles[1].Date != "2026-01-05" || candles[1].Close != 102 {
		t.Fatal(candles)
	}
}

func TestLEAPSPublicHistory(t *testing.T) {
	checkLEAPSPublicHistory(t, memberFixture(t, "http://localhost").db)
}

func TestMySQLSignalHistory(t *testing.T) {
	store := disposableMySQL(t)
	for range 2 {
		auth, err := store.System()
		if err != nil {
			t.Fatal(err)
		}
		auth.Close()
	}
	db, err := store.PublicMarket()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkLEAPSPublicHistory(t, db)
}

func checkLEAPSPublicHistory(t *testing.T, db *sql.DB) {
	t.Helper()
	days := leaps.Align(nil, leaps.ReferenceStart, leaps.ReferenceEnd)
	var stamps []int64
	var prices []float64
	var csv strings.Builder
	csv.WriteString("DATE,OPEN,HIGH,LOW,CLOSE\n")
	for i, day := range days {
		price := 100.0
		if i >= 253 {
			price = 95 + float64((i-253)%30)/5
		}
		dt, _ := time.Parse(time.DateOnly, day.Date)
		stamps = append(stamps, dt.Add(15*time.Hour).Unix())
		prices = append(prices, price)
		fmt.Fprintf(&csv, "%s,30,31,29,30\n", dt.Format("01/02/2006"))
	}
	times, _ := json.Marshal(stamps)
	raw, _ := json.Marshal(prices)
	payload := fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},"timestamp":%s,"indicators":{"quote":[{"close":%s}]}}]}}`, times, raw)
	var calls atomic.Int32
	now := quoteTime(leaps.ReferenceEnd)
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host == "cdn-api.cboe.com" {
			return marketResponse(csv.String() + "01/02/2026,22,23,21,22\n"), nil
		}
		if r.URL.Host != "query1.finance.yahoo.com" {
			t.Errorf("unexpected fallback %s", r.URL.Host)
			return nil, http.ErrNotSupported
		}
		from, _ := strconv.ParseInt(r.URL.Query().Get("period1"), 10, 64)
		if now.Equal(quoteTime(leaps.ReferenceEnd)) {
			if time.Unix(from, 0).UTC().Format(time.DateOnly) != leaps.ReferenceStart {
				t.Error("partial initial window", r.URL)
			}
			return marketResponse(payload), nil
		}
		if time.Unix(from, 0).UTC().Format(time.DateOnly) != "2026-01-02" {
			t.Error("unexpected incremental range", r.URL)
		}
		return dailyResponse("SPY", "Yahoo Finance", "2026-01-02", 102, r)
	})})
	quotes.Clock = func() time.Time { return now }
	app := &service{history: market.NewHistory(quotes, db)}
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
	empty := read(`{"mode":"reference","offline":true}`)
	if empty.Current != nil || empty.Groups[0].Stats[0].Median != nil || calls.Load() != 0 {
		t.Fatal("empty offline reference must not acquire or invent data")
	}
	if send(importPath, "date,close\n2000-01-03,101\n", true).Code != 404 || memberAllowed(importPath, "POST", false) || memberAllowed(importPath, "POST", true) {
		t.Fatal("manual import still registered")
	}
	if send(researchPath, `{"localOnly":true}`, false).Code != 400 {
		t.Fatal("obsolete option accepted")
	}
	result := read(`{"mode":"reference","coverageGroup":"all","options":{"spot":600,"asOf":"2025-12-31T22:00:00Z","mode":"ask","expirySpot":648},
	  "quotes":[{"strike":540,"expiration":"2027-01-15","multiplier":100,"bid":106,"ask":108}]}`)
	if result.Data.CloseCount != len(days) || result.Data.VIXCount != len(days) || result.BuiltinThrough != "" || result.CurrentSource != "Yahoo Finance" ||
		result.Current == nil || result.Current.Date != "2025-12-31" || result.Current.Close == nil || *result.Current.VIX != 30 ||
		result.Groups[0].Stats[2].Count != 6034 || result.Groups[0].Samples[6033].Date != "2024-12-26" {
		t.Fatal("reference calculation did not use persisted source data and coverage")
	}
	if len(result.Options) != 1 || *result.Options[0].Breakeven != 648 || *result.Options[0].ExpiryPnL != 0 ||
		result.Options[0].Count != result.Groups[0].Stats[2].Count || result.Options[0].Overlap != 0 {
		t.Fatalf("option comparison did not use selected year scenarios: %+v", result.Options)
	}
	custom := read(`{"mode":"custom","from":"2001-01-02","to":"2001-01-05"}`)
	if custom.Groups[0].Stats[0].Count != 4 || custom.Groups[0].Samples[0].Date != "2001-01-02" ||
		custom.Groups[0].Samples[0].EntryDate != "2001-01-03" {
		t.Fatalf("custom signal range was not applied: %+v", custom.Groups[0].Samples)
	}
	result.Settings.Cooldown = -1
	body, _ := json.Marshal(leapsRequest{Settings: &result.Settings})
	if response := send(researchPath, string(body), false); response.Code != http.StatusBadRequest {
		t.Fatalf("invalid threshold accepted: %d", response.Code)
	}
	count := func(want int) {
		t.Helper()
		var n int
		if err := db.QueryRow("SELECT COUNT(*) FROM signal_daily").Scan(&n); err != nil || n != want {
			t.Fatal("persisted rows", n, want, err)
		}
	}
	count(2 * len(days))
	// Simulate a restart. Only the DB survives, not the network cache.
	client := market.NewClient(&http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Error("complete history refetched on restart")
		return nil, http.ErrNotSupported
	})})
	client.Clock = quotes.Clock
	history := market.NewHistory(client, db)
	cached := history.Read(context.Background(), now, true)
	if len(cached.Days) != len(days) || cached.SPY.ByDate[leaps.ReferenceStart].Source != "Yahoo Finance" || cached.VIX.ByDate[leaps.ReferenceEnd].Source != "Cboe VIX" {
		t.Fatal("public prices or sources lost")
	}
	if calls.Load() != 2 {
		t.Fatal("duplicated backfill", calls.Load())
	}
	now = quoteTime("2026-01-02")
	next := read(`{"mode":"twoYears"}`)
	if next.Current == nil || next.Current.Date != "2026-01-02" || *next.Current.Close != 102 || *next.Current.VIX != 22 || calls.Load() != 4 {
		t.Fatal(next.Current, calls.Load())
	}
	count(2*len(days) + 2)
	ref := read(`{"mode":"reference"}`)
	if ref.Current.Date != leaps.ReferenceEnd || ref.PublicHistory.Target != leaps.ReferenceEnd || ref.PublicHistory.SPYCount != len(days) || ref.PublicHistory.VIXCount != len(days) || calls.Load() != 4 {
		t.Fatal(ref.Current, ref.PublicHistory, calls.Load())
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
	var stored int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM leaps_daily").Scan(&stored); err != nil || stored != 0 {
		t.Fatal("bundled data leaked into local CSV")
	}
	if _, err := db.Exec("INSERT INTO leaps_daily(date,close) VALUES(?,123.45)", a.To); err != nil {
		t.Fatal(err)
	}
	b := read()
	if b.CurrentSource != "内置 SPY 日线" || *b.Current.Close != *a.Current.Close || b.Current.VIX == nil {
		t.Fatal("legacy workspace price affected signals")
	}
}
