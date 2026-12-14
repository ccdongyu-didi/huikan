package workbench

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDecodeMarketCandlesChecksSymbolAndSortsDates(t *testing.T) {
	const payload = `{"data":{"symbol":"AAPL","tradesTable":{"rows":[
		{"date":"11/04/2026","open":"$100","high":"$110","low":"$99","close":"$108"},
		{"date":"11/03/2026","open":"$103","high":"$104","low":"$95","close":"$101"}]}}}`
	candles, err := decodeMarketCandles(strings.NewReader(payload), "AAPL")
	if err != nil || len(candles) != 2 || candles[0].Date != "2026-11-03" || candles[1].Close != 108 {
		t.Fatalf("unexpected candles: %+v (%v)", candles, err)
	}
	if _, err := decodeMarketCandles(strings.NewReader(payload), "SPY"); err == nil {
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
	candles, err := decodeIndexCandles(strings.NewReader(payload), candleRequest{"XSP", "2026-12-02", "2026-12-04"})
	if err != nil || len(candles) != 1 || candles[0].Date != "2026-12-04" ||
		candles[0].Open != 689.123 || candles[0].Close != 689.213 {
		t.Fatalf("unexpected Cboe candles: %+v (%v)", candles, err)
	}
}
