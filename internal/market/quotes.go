package market

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Range struct {
	Symbol, From, To string
}

func fetchMarketCandles(ctx context.Context, client *http.Client, key Range, assetClass string) ([]Candle, error) {
	query := url.Values{"assetclass": {assetClass}, "fromdate": {key.From}, "todate": {key.To}, "limit": {"350"}}
	symbol := strings.ReplaceAll(key.Symbol, ".", "-")
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://api.nasdaq.com/api/quote/"+url.PathEscape(symbol)+"/historical?"+query.Encode(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	request.Header.Set("Referer", "https://www.nasdaq.com/")
	request.Header.Set("Accept", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, httpFailure(response)
	}
	return DecodeMarketCandles(io.LimitReader(response.Body, 1<<20), symbol)
}

func Source(symbol string) string {
	switch symbol {
	case "SPX", "XSP":
		return "Cboe"
	default:
		return "Nasdaq"
	}
}

func fetchCboeCandles(ctx context.Context, client *http.Client, key Range) ([]Candle, error) {
	ticker := key.Symbol
	if Source(key.Symbol) == "Cboe" {
		ticker = "_" + ticker
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://cdn.cboe.com/api/global/delayed_quotes/charts/historical/"+url.PathEscape(ticker)+".json", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "Mozilla/5.0")
	request.Header.Set("Referer", "https://www.cboe.com/")
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, httpFailure(response)
	}
	body := io.LimitReader(response.Body, 4<<20)
	if Source(key.Symbol) == "Cboe" {
		return DecodeIndexCandles(body, key)
	}
	// Equity rows have numeric prices, unlike the string-valued index feed.
	var payload struct {
		Symbol string
		Data   []Candle
	}
	if err := json.NewDecoder(body).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Symbol != key.Symbol {
		return nil, errSymbol
	}
	if payload.Data == nil {
		return nil, errInvalid
	}
	return payload.Data, nil
}

func completeCandle(c Candle) bool {
	return finite(c.Open) && finite(c.Close) && finite(c.High) && finite(c.Low) && c.Low > 0 && c.Low <= min(c.Open, c.Close) && c.High >= max(c.Open, c.Close)
}

func DecodeIndexCandles(source io.Reader, key Range) ([]Candle, error) {
	var payload struct {
		Symbol string
		Data   []struct{ Date, Open, High, Low, Close string }
	}
	if err := json.NewDecoder(source).Decode(&payload); err != nil {
		return nil, err
	}
	if payload.Symbol != "" && payload.Symbol != key.Symbol && payload.Symbol != "_"+key.Symbol {
		return nil, errSymbol
	}
	if payload.Data == nil {
		return nil, errInvalid
	}
	candles := make([]Candle, 0)
	for _, row := range payload.Data {
		if row.Date < key.From || row.Date > key.To {
			continue
		}
		if _, err := time.Parse(time.DateOnly, row.Date); err != nil {
			continue
		}
		open, _ := strconv.ParseFloat(row.Open, 64)
		high, _ := strconv.ParseFloat(row.High, 64)
		low, _ := strconv.ParseFloat(row.Low, 64)
		closeValue, _ := strconv.ParseFloat(row.Close, 64)
		if !finite(open) || !finite(high) || !finite(low) || !finite(closeValue) ||
			min(open, high, low, closeValue) <= 0 || low > min(open, closeValue) || high < max(open, closeValue) {
			continue
		}
		candles = append(candles, Candle{Date: row.Date, Open: open, High: high, Low: low, Close: closeValue})
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Date < candles[j].Date })
	return candles, nil
}

func DecodeMarketCandles(source io.Reader, symbol string) ([]Candle, error) {
	var payload struct {
		Data struct {
			Symbol      string
			TradesTable struct {
				Rows []struct{ Date, Open, High, Low, Close string }
			}
		}
	}
	if err := json.NewDecoder(source).Decode(&payload); err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.ReplaceAll(payload.Data.Symbol, ".", "-"), symbol) {
		return nil, errSymbol
	}
	if payload.Data.TradesTable.Rows == nil {
		return nil, errInvalid
	}
	candles := make([]Candle, 0, len(payload.Data.TradesTable.Rows))
	for _, row := range payload.Data.TradesTable.Rows {
		date, err := time.Parse("01/02/2006", row.Date)
		if err != nil {
			continue
		}
		item := Candle{Date: date.Format(time.DateOnly)}
		values := []*float64{&item.Open, &item.High, &item.Low, &item.Close}
		for i, price := range []string{row.Open, row.High, row.Low, row.Close} {
			value, err := strconv.ParseFloat(strings.NewReplacer("$", "", ",", "").Replace(strings.TrimSpace(price)), 64)
			if err != nil || !finite(value) || value <= 0 {
				break
			}
			*values[i] = value
		}
		if !completeCandle(item) {
			continue
		}
		candles = append(candles, item)
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Date < candles[j].Date })
	return candles, nil
}

func NewRange(symbol, from, to string) Range { return Range{symbol, from, to} }
