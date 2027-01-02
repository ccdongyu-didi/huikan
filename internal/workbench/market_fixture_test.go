package workbench

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Use the production wire decoders even for single-price fixtures. Unplanned
// requests cannot escape the test process.
func dailyResponse(symbol, feed, date string, price float64, r *http.Request) (*http.Response, error) {
	day, _ := time.Parse(time.DateOnly, date)
	stamp := day.Add(15 * time.Hour).Unix()
	body := ""
	switch {
	case feed == "Nasdaq" && r.URL.Host == "api.nasdaq.com":
		body = fmt.Sprintf(`{"data":{"symbol":"%s","tradesTable":{"rows":[{"date":"%s","open":"%[3]g","high":"%[3]g","low":"%[3]g","close":"%[3]g"}]}}}`, symbol, day.Format("01/02/2006"), price)
	case feed == "Yahoo Finance" && r.URL.Host == "query1.finance.yahoo.com" && r.URL.Query().Get("interval") == "1d":
		body = fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"%s","currency":"USD","dataGranularity":"1d"},"timestamp":[%d],"indicators":{"quote":[{"close":[%g]}]}}]}}`, symbol, stamp, price)
	case feed == "Yahoo Finance 昨收" && r.URL.Query().Get("interval") == "5m":
		body = previousCloseBody(stamp+86400, stamp+86400, price)
	case feed == "Cboe" && r.URL.Host == "cdn.cboe.com":
		body = fmt.Sprintf(`{"symbol":"%s","data":[{"date":"%s","open":%[3]g,"high":%[3]g,"low":%[3]g,"close":%[3]g}]}`, symbol, date, price)
	default:
		return nil, io.ErrUnexpectedEOF
	}
	return marketResponse(body), nil
}

func previousCloseBody(quote, bar int64, price float64) string {
	return fmt.Sprintf(`{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"5m","exchangeTimezoneName":"America/New_York","regularMarketTime":%d,"previousClose":%g},"timestamp":[%d]}]}}`, quote, price, bar)
}

func marketResponse(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}
func mockDaily(t *testing.T, symbol, feed, date string, price float64) {
	t.Helper()
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) { return dailyResponse(symbol, feed, date, price, r) })})
}
