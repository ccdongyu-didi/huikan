package workbench

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/market"
)

func TestChartFallsBackAfterNasdaqFailure(t *testing.T) {
	for symbol, ticker := range map[string]string{"QQQ": "QQQ", "MSFT": "MSFT", "IWM": "IWM", "BRK.B": "BRK-B"} {
		t.Run(symbol, func(t *testing.T) {
			t.Setenv("NO_PROXY", "*")
			key := market.NewRange(symbol, "2025-11-24", "2025-12-05")
			payload := `{"chart":{"result":[{"meta":{"symbol":"` + ticker + `","currency":"USD","dataGranularity":"1d"},
 "timestamp":[1764858600],"indicators":{"quote":[{"open":[105],"high":[109],"low":[104],"close":[108]}]}}]}}`
			if _, err := market.ReadYahooFallbackCloses(strings.NewReader(strings.Replace(payload, ticker, "SPY", 1)), key); err == nil {
				t.Fatal("accepted SPY quotes for another symbol")
			}
			mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host == "api.nasdaq.com" {
					return nil, io.ErrUnexpectedEOF
				}
				if r.URL.Host != "query1.finance.yahoo.com" || r.URL.Path != "/v8/finance/chart/"+ticker {
					t.Fatalf("unexpected URL %s", r.URL)
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
			})})
			candles, source, stale, err := quotes.ChartCandles(context.Background(), key, time.Now())
			if err != nil || source != "Yahoo Finance" || stale || len(candles) != 1 || candles[0].Close != 108 {
				t.Fatalf("chart fallback: %v %s stale=%v err=%v", candles, source, stale, err)
			}
		})
	}
}

func TestSPYChartUsesCompleteBackupCandlesWhenPrimaryIsEmpty(t *testing.T) {
	mockQuotes(t, snapshotHTTP)
	key := market.NewRange("SPY", "2025-11-24", "2025-12-05")
	now := time.Now()
	const payload = `{"chart":{"result":[{
		"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},
		"timestamp":[1764858600,1764945000],
		"indicators":{"quote":[{"open":[105,107],"high":[109,110],"low":[104,null],"close":[108,109]}]}
	}]}}`
	candles, err := market.ReadYahooFallbackCloses(strings.NewReader(payload), key)
	if err != nil {
		t.Fatal(err)
	}
	quotes.Primary.Store(key, []spyCandle{}, now)
	quotes.Yahoo.Store(key, candles, now)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/api/market/candles?symbol=SPY&from=2025-12-04&to=2025-12-05", nil)
	serveMarketCandles(w, r, "")
	var result struct {
		Source  string
		Candles []spyCandle
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK ||
		result.Source != "Yahoo Finance" || len(result.Candles) != 1 ||
		result.Candles[0] != (spyCandle{Date: "2025-12-04", Open: 105, High: 109, Low: 104, Close: 108}) {
		t.Fatalf("unexpected backup chart: HTTP %d %s", w.Code, w.Body.String())
	}
}

func TestJournalCandleSessions(t *testing.T) {
	// The chart may include prior prices, but the replay calendar is limited
	// to the requested range. Jan 1 and the weekend are not missing quotes.
	r := httptest.NewRequest(http.MethodGet, "/api/market/candles?symbol=SPY&from=2025-12-31&to=2026-01-05&sessions=1", nil)
	r = r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, identity{Demo: true}))
	w := httptest.NewRecorder()
	serveMarketCandles(w, r, "")
	var result struct {
		Source   string
		Sessions []string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || w.Code != http.StatusOK ||
		result.Source != "模拟日线" || strings.Join(result.Sessions, ",") != "2025-12-31,2026-01-02,2026-01-05" {
		t.Fatalf("journal sessions: HTTP %d %s", w.Code, w.Body.String())
	}
}

func TestDecodeMarketCandlesChecksSymbolAndSortsDates(t *testing.T) {
	const payload = `{"data":{"symbol":"AAPL","tradesTable":{"rows":[
		{"date":"11/04/2026","open":"$100","high":"$110","low":"$99","close":"$108"},
		{"date":"11/03/2026","open":"$103","high":"$104","low":"$95","close":"$101"}]}}}`
	candles, err := market.DecodeMarketCandles(strings.NewReader(payload), "AAPL")
	if err != nil || len(candles) != 2 || candles[0].Date != "2026-11-03" || candles[1].Close != 108 {
		t.Fatalf("unexpected candles: %+v (%v)", candles, err)
	}
	if _, err := market.DecodeMarketCandles(strings.NewReader(payload), "SPY"); err == nil {
		t.Fatal("accepted another ticker's data")
	}
}

func TestMarketCandlesRejectsInvalidFilters(t *testing.T) {
	for _, path := range []string{
		"/api/market/candles?symbol=SPY/QQQ",
		"/api/market/candles?symbol=SPY&from=2025-01-01",
		"/api/market/candles?symbol=QQQ&from=2025-02-01&to=2025-01-31",
		"/api/market/candles?symbol=AAPL&from=2023-01-01&to=2025-01-01",
	} {
		r := httptest.NewRecorder()
		serveMarketCandles(r, httptest.NewRequest(http.MethodGet, path, nil), "")
		if r.Code != http.StatusBadRequest {
			t.Fatalf("%s: HTTP %d", path, r.Code)
		}
	}
}

func TestDecodeIndexCandlesKeepsActualOHLCInRange(t *testing.T) {
	const payload = `{"data":[
		{"date":"2026-12-04","open":"689.123","high":"690.00","low":"688.01","close":"689.213"},
		{"date":"2026-12-02","open":"0.000000","high":"680.00","low":"677.00","close":"679.00"},
		{"date":"2026-12-01","open":"679.00","high":"681.00","low":"677.00","close":"680.00"}
	]}`
	candles, err := market.DecodeIndexCandles(strings.NewReader(payload), market.NewRange("XSP", "2026-12-02", "2026-12-04"))
	if err != nil || len(candles) != 1 || candles[0].Date != "2026-12-04" ||
		candles[0].Open != 689.123 || candles[0].Close != 689.213 {
		t.Fatalf("unexpected Cboe candles: %+v (%v)", candles, err)
	}
}

func TestChartReportsMissingCompletedSession(t *testing.T) {
	mockQuotes(t, snapshotHTTP)
	now := time.Now().UTC()
	last := calendar.CompletedSession(now)
	key := market.NewRange("MSFT", now.AddDate(0, -13, 0).Format(time.DateOnly), now.Format(time.DateOnly))
	quotes.Primary.Store(key, []spyCandle{{Date: key.From}}, now)
	w := httptest.NewRecorder()
	serveMarketCandles(w, httptest.NewRequest("GET", "/api/market/candles?symbol=MSFT", nil), "")
	var result struct{ MissingSession string }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || result.MissingSession != last {
		t.Fatal(w.Body.String())
	}
}

func TestSPYPreviousCloseSession(t *testing.T) {
	const body = `{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"5m","exchangeTimezoneName":"America/New_York","regularMarketTime":1798040590,"previousClose":728.7},"timestamp":[1798036200]}]}}`
	now := time.Unix(1798040600, 0)
	const target = "2026-12-22"
	if p, err := market.ReadSPYPreviousClose(strings.NewReader(body), target, now); err != nil || p != 728.7 {
		t.Fatal(p, err)
	}
	for _, tc := range []struct{ body, date string }{
		{body, "2026-12-21"}, {body, "2026-12-23"},
		{strings.Replace(body, "SPY", "QQQ", 1), target},
		{strings.Replace(body, "728.7", "null", 1), target},
		{strings.Replace(body, "1798036200", "1797949800", 1), target},
	} {
		if _, err := market.ReadSPYPreviousClose(strings.NewReader(tc.body), tc.date, now); err == nil {
			t.Fatal(tc)
		}
	}
}

func TestSPYCloseSourcePriority(t *testing.T) {
	s, _ := stressFixture(t)
	checkMarketStore(t, s)
}

func TestMySQLMarketStore(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("market")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	checkMarketStore(t, &service{db: db})
}

func checkMarketStore(t *testing.T, s *service) {
	t.Helper()
	ctx := context.Background()
	const date = "2025-12-18"
	key := market.NewRange("SPY", date, "2025-12-21")
	demo := (&service{db: s.db, demo: true}).marketStore()
	if err := demo.SaveCloses(ctx, key, []market.Candle{{Date: date, Close: 999}}, "Nasdaq"); err != nil {
		t.Fatal(err)
	}
	if err := demo.SaveDays(ctx, []market.Day{{Date: date}}); err == nil {
		t.Fatal("demo import accepted")
	}
	store := s.marketStore()
	for _, tc := range []struct {
		source      string
		price, want float64
		wantSource  string
	}{
		{"Yahoo Finance 昨收", 100, 100, "Yahoo Finance 昨收"},
		{"Cboe", 100.5, 100.5, "Cboe"},
		{"Yahoo Finance 昨收", 99, 100.5, "Cboe"},
		{"Yahoo Finance", 101, 101, "Yahoo Finance"},
		{"Cboe", 99, 101, "Yahoo Finance"},
		{"Yahoo Finance 昨收", 99, 101, "Yahoo Finance"},
		{"Nasdaq", 102, 102, "Nasdaq"},
		{"Cboe", 99, 102, "Nasdaq"},
		{"Yahoo Finance", 103, 102, "Nasdaq"},
	} {
		rows := []market.Candle{{Date: date, Close: tc.price}, {Date: "2025-12-17", Close: 50}, {Date: "2025-12-19", Close: 0}, {Date: "2025-12-20", Close: 88}}
		if err := store.SaveCloses(ctx, key, rows, tc.source); err != nil {
			t.Fatal(err)
		}
		var n int
		if err := s.db.QueryRow("SELECT COUNT(*) FROM market_closes WHERE symbol='SPY'").Scan(&n); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		price, source, err := store.SessionClose(ctx, ctx, "SPY", date)
		if err != nil || price != tc.want || source != tc.wantSource {
			t.Fatal(tc, price, source, err)
		}
	}
	for _, line := range []string{"110,.", " ,29", "111,"} {
		days, err := market.ReadCompletedCSV(strings.NewReader("date,close,vix\n"+date+","+line), time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SaveDays(ctx, days); err != nil {
			t.Fatal(err)
		}
	}
	price, source, err := store.SessionClose(ctx, ctx, "SPY", date)
	if err != nil || price != 111 || source != "本地 CSV" {
		t.Fatal(price, source, err)
	}
	vix, err := market.ReadVIX(ctx, s.db, date)
	if err != nil || vix[date] != 29 {
		t.Fatal(vix, err)
	}
}

func mockQuotes(t *testing.T, client *http.Client) {
	t.Helper()
	old := quotes
	quotes = market.NewClient(client)
	t.Cleanup(func() { quotes = old })
}

// Tests with deliberate gaps in both caches must not consult a live provider.
func mockOfflineQuotes(t *testing.T) {
	t.Helper()
	t.Setenv("NO_PROXY", "*")
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, io.ErrUnexpectedEOF
	})})
}

func TestSessionCloseCboeRequiresMatchingSession(t *testing.T) {
	t.Setenv("NO_PROXY", "*")
	ctx := context.Background()
	const date = "2025-12-18"
	for _, tc := range []struct {
		name, body string
		want       float64
	}{
		{"same day", `{"symbol":"MSFT","data":[{"date":"2025-12-18","open":101,"high":104,"low":99,"close":102}]}`, 102},
		{"another symbol", `{"symbol":"SPY","data":[{"date":"2025-12-18","open":101,"high":104,"low":99,"close":102}]}`, 0},
		{"partial candle", `{"symbol":"MSFT","data":[{"date":"2025-12-18","open":101,"high":104,"close":102}]}`, 0},
		{"previous day", `{"symbol":"MSFT","data":[{"date":"2025-12-17","open":101,"high":104,"low":99,"close":102}]}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := stressFixture(t)
			mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "cdn.cboe.com" || !strings.HasSuffix(r.URL.Path, "/MSFT.json") {
					t.Fatal(r.URL)
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})})
			// Both providers returned valid ranges but neither covers this session.
			key := market.NewRange("MSFT", "2025-11-18", date)
			for _, cache := range []*market.CandleCache{&quotes.Primary, &quotes.Yahoo} {
				cache.Store(key, []spyCandle{{Date: "2025-12-17", Close: 100}}, time.Now())
			}
			price, source, err := s.marketStore().SessionClose(ctx, ctx, "MSFT", date)
			if price != tc.want || (err == nil) != (tc.want > 0) || (tc.want > 0 && source != "Cboe") {
				t.Fatal(price, source, err)
			}
			var stored int
			if err := s.db.QueryRow("SELECT COUNT(*) FROM market_closes WHERE symbol='MSFT' AND session=?", date).Scan(&stored); err != nil || (stored == 1) != (tc.want > 0) {
				t.Fatal(stored, err)
			}
			if price, source, err := s.marketStore().SessionClose(ctx, ctx, "MSFT", "2025-12-17"); err != nil || price != 100 || source != "Nasdaq" {
				t.Fatal("lower-priority range replaced a stored close", price, source, err)
			}
		})
	}
}

func TestSessionCloseDoesNotRetryRateLimitedYahoo(t *testing.T) {
	t.Setenv("NO_PROXY", "*")
	s, _ := stressFixture(t)
	yahoo := 0
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "query1.finance.yahoo.com":
			yahoo++
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
		case "cdn.cboe.com":
			return nil, context.DeadlineExceeded
		}
		return nil, io.ErrUnexpectedEOF
	})})
	ctx := context.Background()
	price, _, err := s.marketStore().SessionClose(ctx, ctx, "SPY", latestCompletedSession())
	if err == nil || price != 0 || yahoo != 1 || !strings.Contains(err.Error(), "Yahoo Finance 请求受限（HTTP 429）") ||
		!strings.Contains(err.Error(), "Cboe 请求超时") || strings.Contains(err.Error(), "https://") {
		t.Fatal(price, err, yahoo)
	}
}

func TestChartCboeEquityFallback(t *testing.T) {
	t.Setenv("NO_PROXY", "*")
	const payload = `{"symbol":"SPY","data":[
		{"date":"2025-12-08","open":100,"high":105,"low":98,"close":102},
		{"date":"2025-12-06","open":100,"high":105,"low":98,"close":102},
		{"date":"2025-12-05","open":100,"high":105,"low":null,"close":102},
		{"date":"2025-12-04","open":100,"high":105,"low":98,"close":102},
		{"date":"2025-11-21","open":100,"high":105,"low":98,"close":102}
	]}`
	calls := 0
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.nasdaq.com":
			return nil, io.ErrUnexpectedEOF
		case "query1.finance.yahoo.com":
			return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
		case "cdn.cboe.com":
			calls++
			if !strings.HasSuffix(r.URL.Path, "/SPY.json") && !strings.HasSuffix(r.URL.Path, "/MSFT.json") {
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
		default:
			t.Fatal(r.URL)
			return nil, io.ErrUnexpectedEOF
		}
	})})
	now := time.Date(2025, 12, 8, 15, 0, 0, 0, time.UTC)
	key := market.NewRange("SPY", "2025-11-24", "2025-12-08")
	for range 2 {
		rows, source, stale, err := quotes.ChartCandles(context.Background(), key, now)
		if err != nil || source != "Cboe" || stale || len(rows) != 1 || rows[0].Date != "2025-12-04" || rows[0].Close != 102 || calls != 1 {
			t.Fatal(rows, source, stale, err, calls)
		}
	}
	key.Symbol = "MSFT"
	if _, _, _, err := quotes.ChartCandles(context.Background(), key, now); err == nil {
		t.Fatal("accepted another symbol's candles")
	}
}
