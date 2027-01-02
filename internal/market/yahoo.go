package market

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"huikan/internal/calendar"
)

func yahooSymbol(symbol string) string {
	return strings.ReplaceAll(symbol, ".", "-")
}

func fetchYahoo(ctx context.Context, client *http.Client, key Range) ([]Candle, error) {
	// The feed's end boundary is exclusive.
	from, err := time.Parse(time.DateOnly, key.From)
	if err != nil {
		return nil, err
	}
	to, err := time.Parse(time.DateOnly, key.To)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"period1":  {strconv.FormatInt(from.Unix(), 10)},
		"period2":  {strconv.FormatInt(to.AddDate(0, 0, 1).Add(6*time.Hour).Unix(), 10)},
		"interval": {"1d"},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://query1.finance.yahoo.com/v8/finance/chart/"+url.PathEscape(yahooSymbol(key.Symbol))+"?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Mozilla/5.0")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, httpFailure(response)
	}
	candles, err := ReadYahooFallbackCloses(io.LimitReader(response.Body, 1<<20), key)
	if err != nil {
		return nil, err
	}
	return candles, nil
}

func ReadYahooFallbackCloses(reader io.Reader, key Range) ([]Candle, error) {
	var payload struct {
		Chart struct {
			Result []struct {
				Meta       struct{ Symbol, Currency, DataGranularity string }
				Timestamp  []int64
				Indicators struct {
					Quote []struct{ Open, High, Low, Close []*float64 }
				}
			}
		}
	}
	if err := json.NewDecoder(reader).Decode(&payload); err != nil {
		return nil, err
	}
	if len(payload.Chart.Result) != 1 {
		return nil, errors.New("missing Yahoo Finance history")
	}
	result := payload.Chart.Result[0]
	if result.Meta.Symbol != yahooSymbol(key.Symbol) {
		return nil, errSymbol
	}
	if result.Timestamp == nil || result.Meta.Currency != "USD" || result.Meta.DataGranularity != "1d" ||
		len(result.Indicators.Quote) != 1 || len(result.Indicators.Quote[0].Close) != len(result.Timestamp) {
		return nil, errors.New("invalid Yahoo Finance daily quote")
	}
	// US daily quotes are stamped at the session open, on the same calendar date in UTC.
	quote := result.Indicators.Quote[0]
	candles := make([]Candle, 0, len(quote.Close))
	for i, timestamp := range result.Timestamp {
		date, close := time.Unix(timestamp, 0).UTC().Format(time.DateOnly), quote.Close[i]
		if date < key.From || date > key.To || !calendar.IsSession(date) || close == nil || !finite(*close) || *close <= 0 {
			continue
		}
		candles = append(candles, Candle{
			Date: date, Close: *close,
			Open: yahooDailyPrice(quote.Open, i), High: yahooDailyPrice(quote.High, i), Low: yahooDailyPrice(quote.Low, i),
		})
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Date < candles[j].Date })
	return candles, nil
}

func yahooDailyPrice(values []*float64, index int) float64 {
	if index >= len(values) || values[index] == nil || !finite(*values[index]) || *values[index] <= 0 {
		return 0
	}
	return *values[index]
}

// A one-day intraday response identifies the session whose previousClose
// we can use. Never treat its live quote as a completed daily candle.
func fetchPrevious(ctx context.Context, client *http.Client, target string, now time.Time) (float64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://query1.finance.yahoo.com/v8/finance/chart/SPY?interval=5m&range=1d", nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, httpFailure(resp)
	}
	return ReadSPYPreviousClose(io.LimitReader(resp.Body, 1<<20), target, now)
}

func ReadSPYPreviousClose(r io.Reader, target string, now time.Time) (float64, error) {
	var payload struct {
		Chart struct {
			Result []struct {
				Meta struct {
					Symbol, Currency, DataGranularity, ExchangeTimezoneName string
					RegularMarketTime                                       int64
					PreviousClose                                           float64
				}
				Timestamp []int64
			}
		}
	}
	invalid := errors.New("无法核实 SPY 昨收价对应的交易日")
	if json.NewDecoder(r).Decode(&payload) != nil || len(payload.Chart.Result) != 1 {
		return 0, invalid
	}
	result := payload.Chart.Result[0]
	m := result.Meta
	if m.Symbol != "SPY" || m.Currency != "USD" || m.DataGranularity != "5m" || m.ExchangeTimezoneName != "America/New_York" ||
		!finite(m.PreviousClose) || m.PreviousClose <= 0 || len(result.Timestamp) == 0 {
		return 0, invalid
	}
	// Both the quote and every bar must attest to the next regular session.
	// A New York evening quote may already be tomorrow in UTC.
	quote := time.Unix(m.RegularMarketTime, 0)
	open, close, ok := calendar.RegularHours(quote)
	if !ok || calendar.PreviousSession(open).Format(time.DateOnly) != target {
		return 0, invalid
	}
	inSession := func(t time.Time) bool {
		return !t.Before(open) && !t.After(close) && !t.After(now.Add(time.Minute))
	}
	if !inSession(quote) {
		return 0, invalid
	}
	for _, ts := range result.Timestamp {
		if !inSession(time.Unix(ts, 0)) {
			return 0, invalid
		}
	}
	return m.PreviousClose, nil
}
