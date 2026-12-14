package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type spyCandle struct {
	Date  string  `json:"date"`
	Open  float64 `json:"open"`
	High  float64 `json:"high"`
	Low   float64 `json:"low"`
	Close float64 `json:"close"`
}

type candleRequest struct {
	symbol, from, to string
}

type cachedCandles struct {
	candles []spyCandle
	fetched time.Time
}

var marketCandles = struct {
	sync.Mutex
	entries map[candleRequest]cachedCandles
}{entries: make(map[candleRequest]cachedCandles)}

func serveSPYHistory(w http.ResponseWriter, r *http.Request) {
	serveMarketCandles(w, r, "SPY")
}

func serveMarketCandles(w http.ResponseWriter, r *http.Request, symbol string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	query := r.URL.Query()
	if symbol == "" {
		symbol = strings.ToUpper(strings.TrimSpace(query.Get("symbol")))
	}
	if !reviewSymbol.MatchString(symbol) {
		writeError(w, http.StatusBadRequest, "请输入有效的美股标的代码")
		return
	}
	now := time.Now().UTC()
	from, to := now.AddDate(0, -13, 0), now
	if query.Get("from") != "" || query.Get("to") != "" {
		var fromErr, toErr error
		from, fromErr = time.Parse(time.DateOnly, query.Get("from"))
		to, toErr = time.Parse(time.DateOnly, query.Get("to"))
		if fromErr != nil || toErr != nil || from.After(to) || to.Format(time.DateOnly) > now.AddDate(0, 0, 1).Format(time.DateOnly) ||
			to.Sub(from) > 366*24*time.Hour {
			writeError(w, http.StatusBadRequest, "请选择有效日期范围，自定义区间最长 366 天")
			return
		}
		// Keep a few preceding sessions available for the first displayed daily change.
		from = from.AddDate(0, 0, -10)
	}
	req := candleRequest{symbol, from.Format(time.DateOnly), to.Format(time.DateOnly)}
	candles, stale, err := getMarketCandles(r, req, now)
	if err != nil {
		log.Printf("load %s daily candles: %v", symbol, err)
		writeError(w, http.StatusBadGateway, "暂时无法获取 "+symbol+" 日线，请检查标的或稍后重试")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Symbol  string      `json:"symbol"`
		Source  string      `json:"source"`
		Candles []spyCandle `json:"candles"`
		Stale   bool        `json:"stale"`
	}{symbol, candleSource(symbol), candles, stale})
}

func getMarketCandles(r *http.Request, key candleRequest, now time.Time) ([]spyCandle, bool, error) {
	marketCandles.Lock()
	cached, exists := marketCandles.entries[key]
	marketCandles.Unlock()
	if exists && now.Sub(cached.fetched) < 30*time.Minute {
		return cached.candles, false, nil
	}
	classes := []string{"stocks", "etf"}
	switch key.symbol {
	case "SPY", "QQQ", "IWM", "DIA", "VOO", "VTI", "IVV", "TLT", "GLD":
		classes[0], classes[1] = classes[1], classes[0]
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	client, closeClient := marketDataHTTP(ctx)
	defer closeClient()
	if candleSource(key.symbol) == "Cboe" {
		candles, err := fetchIndexCandles(ctx, client, key)
		if err == nil {
			cacheMarketCandles(key, candles, now)
			return candles, false, nil
		}
		if exists {
			return cached.candles, true, nil
		}
		return nil, false, err
	}
	var lastErr error
	foundEmpty := false
	for _, class := range classes {
		candles, err := fetchMarketCandles(ctx, client, key, class)
		if err != nil {
			lastErr = err
			continue
		}
		if len(candles) == 0 {
			foundEmpty = true
			continue
		}
		cacheMarketCandles(key, candles, now)
		return candles, false, nil
	}
	if exists {
		return cached.candles, true, nil
	}
	if foundEmpty {
		candles := []spyCandle{}
		standard := candleRequest{key.symbol, now.AddDate(0, -13, 0).Format(time.DateOnly), now.Format(time.DateOnly)}
		if key != standard && key.to >= standard.from && key.to <= standard.to {
			// Some Nasdaq responses omit rows for a narrow range even when the
			// same sessions are present in the standard recent history.
			history, stale, err := getMarketCandles(r.WithContext(ctx), standard, now)
			if err == nil {
				for _, candle := range history {
					if candle.Date >= key.from && candle.Date <= key.to {
						candles = append(candles, candle)
					}
				}
				if len(candles) > 0 && stale {
					return candles, true, nil
				}
			}
		}
		cacheMarketCandles(key, candles, now)
		return candles, false, nil
	}
	return nil, false, lastErr
}

func cacheMarketCandles(key candleRequest, candles []spyCandle, now time.Time) {
	marketCandles.Lock()
	defer marketCandles.Unlock()
	if len(marketCandles.entries) >= 48 {
		var oldestKey candleRequest
		var oldest time.Time
		for candidate, entry := range marketCandles.entries {
			if oldest.IsZero() || entry.fetched.Before(oldest) {
				oldestKey, oldest = candidate, entry.fetched
			}
		}
		delete(marketCandles.entries, oldestKey)
	}
	marketCandles.entries[key] = cachedCandles{candles, now}
}

func fetchMarketCandles(ctx context.Context, client *http.Client, key candleRequest, assetClass string) ([]spyCandle, error) {
	query := url.Values{"assetclass": {assetClass}, "fromdate": {key.from}, "todate": {key.to}, "limit": {"350"}}
	symbol := strings.ReplaceAll(key.symbol, ".", "-")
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
		return nil, fmt.Errorf("Nasdaq HTTP %d", response.StatusCode)
	}
	return decodeMarketCandles(io.LimitReader(response.Body, 1<<20), symbol)
}

func candleSource(symbol string) string {
	switch symbol {
	case "SPX", "XSP":
		return "Cboe"
	default:
		return "Nasdaq"
	}
}

func fetchIndexCandles(ctx context.Context, client *http.Client, key candleRequest) ([]spyCandle, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet,
		"https://cdn.cboe.com/api/global/delayed_quotes/charts/historical/_"+key.symbol+".json", nil)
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
		return nil, fmt.Errorf("Cboe HTTP %d", response.StatusCode)
	}
	return decodeIndexCandles(io.LimitReader(response.Body, 4<<20), key)
}

func decodeIndexCandles(source io.Reader, key candleRequest) ([]spyCandle, error) {
	var payload struct {
		Data []struct{ Date, Open, High, Low, Close string }
	}
	if err := json.NewDecoder(source).Decode(&payload); err != nil {
		return nil, err
	}
	if len(payload.Data) == 0 {
		return nil, errors.New("Cboe index history is empty")
	}
	candles := make([]spyCandle, 0)
	for _, row := range payload.Data {
		if row.Date < key.from || row.Date > key.to {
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
		candles = append(candles, spyCandle{row.Date, open, high, low, closeValue})
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Date < candles[j].Date })
	return candles, nil
}

func decodeMarketCandles(source io.Reader, symbol string) ([]spyCandle, error) {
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
		return nil, errors.New("Nasdaq response does not match the requested symbol")
	}
	candles := make([]spyCandle, 0, len(payload.Data.TradesTable.Rows))
	for _, row := range payload.Data.TradesTable.Rows {
		date, err := time.Parse("01/02/2006", row.Date)
		if err != nil {
			return nil, err
		}
		item := spyCandle{Date: date.Format(time.DateOnly)}
		values := []*float64{&item.Open, &item.High, &item.Low, &item.Close}
		for i, price := range []string{row.Open, row.High, row.Low, row.Close} {
			value, err := strconv.ParseFloat(strings.NewReplacer("$", "", ",", "").Replace(strings.TrimSpace(price)), 64)
			if err != nil || !finite(value) || value <= 0 {
				return nil, fmt.Errorf("invalid Nasdaq price for %s", item.Date)
			}
			*values[i] = value
		}
		if item.Low > min(item.Open, item.Close) || item.High < max(item.Open, item.Close) {
			return nil, fmt.Errorf("inconsistent Nasdaq candle for %s", item.Date)
		}
		candles = append(candles, item)
	}
	sort.Slice(candles, func(i, j int) bool { return candles[i].Date < candles[j].Date })
	return candles, nil
}
