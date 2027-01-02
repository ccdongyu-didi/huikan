package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/httpx"
)

type Range struct {
	Symbol, From, To string
}

type quoteHTTPError struct {
	feed   string
	status int
}

func (e quoteHTTPError) Error() string { return fmt.Sprintf("%s HTTP %d", e.feed, e.status) }

type cachedCandles struct {
	candles []Candle
	fetched time.Time
}

type CandleCache struct {
	sync.Mutex
	entries map[Range]cachedCandles
}

func (c *Client) ChartCandles(parent context.Context, key Range, now time.Time) ([]Candle, string, bool, error) {
	source := Source(key.Symbol)
	if source == "Cboe" {
		candles, stale, err := c.Candles(parent, key, now)
		return candles, source, stale, err
	}

	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	candles, stale, err := c.Candles(ctx, key, now)
	cancel()
	if err == nil && !stale && len(candles) > 0 {
		return candles, source, stale, nil
	}

	// Keep the open session out of the fallback daily series.
	key.To = min(key.To, calendar.CompletedSession(now))
	if key.From <= key.To {
		// Leave room for Cboe within the server's 15-second write timeout.
		yahooCtx, stop := context.WithTimeout(parent, 5*time.Second)
		backup, backupErr := c.YahooCandles(yahooCtx, key)
		stop()
		var complete []Candle
		for _, candle := range backup {
			if completeCandle(candle) {
				complete = append(complete, candle)
			}
		}
		if len(complete) > 0 && (len(candles) == 0 || complete[len(complete)-1].Date >= candles[len(candles)-1].Date) {
			return complete, "Yahoo Finance", false, nil
		}
		if len(complete) == 0 && len(candles) == 0 && parent.Err() == nil {
			equities, cached, cboeErr := c.cboeEquityCandles(parent, key, now)
			if cboeErr == nil {
				return equities, "Cboe", cached, nil
			}
			if err != nil {
				err = errors.Join(err, backupErr, cboeErr)
			}
		}
	}
	return candles, source, stale, err
}

func (c *Client) Candles(parent context.Context, key Range, now time.Time) ([]Candle, bool, error) {
	c.Primary.Lock()
	cached, exists := c.Primary.entries[key]
	c.Primary.Unlock()
	if exists && now.Sub(cached.fetched) < 30*time.Minute {
		return cached.candles, false, nil
	}
	classes := []string{"stocks", "etf"}
	switch key.Symbol {
	case "SPY", "QQQ", "IWM", "DIA", "VOO", "VTI", "IVV", "TLT", "GLD":
		classes[0], classes[1] = classes[1], classes[0]
	}
	ctx, cancel := context.WithTimeout(parent, 12*time.Second)
	defer cancel()
	client, closeClient := httpx.WithSystemProxy(ctx, c.http)
	defer closeClient()
	if Source(key.Symbol) == "Cboe" {
		candles, err := fetchCboeCandles(ctx, client, key)
		if err == nil {
			c.Primary.Store(key, candles, now)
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
		c.Primary.Store(key, candles, now)
		return candles, false, nil
	}
	if exists {
		return cached.candles, true, nil
	}
	if foundEmpty {
		candles := []Candle{}
		standard := Range{key.Symbol, now.AddDate(0, -13, 0).Format(time.DateOnly), now.Format(time.DateOnly)}
		if key != standard && key.To >= standard.From && key.To <= standard.To {
			// Some Nasdaq responses omit rows for a narrow range even when the
			// same sessions are present in the standard recent history.
			history, stale, err := c.Candles(ctx, standard, now)
			if err == nil {
				for _, candle := range history {
					if candle.Date >= key.From && candle.Date <= key.To {
						candles = append(candles, candle)
					}
				}
				if len(candles) > 0 && stale {
					return candles, true, nil
				}
			}
		}
		c.Primary.Store(key, candles, now)
		return candles, false, nil
	}
	return nil, false, lastErr
}

func (cache *CandleCache) Store(key Range, candles []Candle, now time.Time) {
	cache.Lock()
	defer cache.Unlock()
	if _, exists := cache.entries[key]; !exists && len(cache.entries) >= 48 {
		var oldestKey Range
		var oldest time.Time
		for candidate, entry := range cache.entries {
			if oldest.IsZero() || entry.fetched.Before(oldest) {
				oldestKey, oldest = candidate, entry.fetched
			}
		}
		delete(cache.entries, oldestKey)
	}
	cache.entries[key] = cachedCandles{candles, now}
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
		return nil, quoteHTTPError{"Nasdaq", response.StatusCode}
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
		return nil, quoteHTTPError{"Cboe", response.StatusCode}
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
		return nil, errors.New("Cboe response does not match the requested symbol")
	}
	var rows []Candle
	for _, row := range payload.Data {
		if key.From <= row.Date && row.Date <= key.To && calendar.IsSession(row.Date) && completeCandle(row) {
			rows = append(rows, row)
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("no usable Cboe daily candles")
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Date < rows[j].Date })
	return rows, nil
}

func completeCandle(c Candle) bool {
	return c.Low > 0 && c.Low <= min(c.Open, c.Close) && c.High >= max(c.Open, c.Close)
}

// Chart and valuation callers both cap the range at a completed session.
// Keep this cache separate from Nasdaq so a retry cannot mislabel the feed.
func (c *Client) cboeEquityCandles(parent context.Context, key Range, now time.Time) ([]Candle, bool, error) {
	c.cboe.Lock()
	entry, exists := c.cboe.entries[key]
	c.cboe.Unlock()
	if exists && now.Sub(entry.fetched) < 5*time.Minute {
		return entry.candles, false, nil
	}
	ctx, cancel := context.WithTimeout(parent, 4*time.Second)
	defer cancel()
	client, closeClient := httpx.WithSystemProxy(ctx, c.http)
	defer closeClient()
	rows, err := fetchCboeCandles(ctx, client, key)
	if err == nil {
		c.cboe.Store(key, rows, now)
	} else if exists {
		return entry.candles, true, nil
	}
	return rows, false, err
}

func DecodeIndexCandles(source io.Reader, key Range) ([]Candle, error) {
	var payload struct {
		Data []struct{ Date, Open, High, Low, Close string }
	}
	if err := json.NewDecoder(source).Decode(&payload); err != nil {
		return nil, err
	}
	if len(payload.Data) == 0 {
		return nil, errors.New("Cboe index history is empty")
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
		return nil, errors.New("Nasdaq response does not match the requested symbol")
	}
	candles := make([]Candle, 0, len(payload.Data.TradesTable.Rows))
	for _, row := range payload.Data.TradesTable.Rows {
		date, err := time.Parse("01/02/2006", row.Date)
		if err != nil {
			return nil, err
		}
		item := Candle{Date: date.Format(time.DateOnly)}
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

// Client caches only public quotes and indicators, never workspace data.
type Client struct {
	http           *http.Client
	Primary, Yahoo CandleCache
	cboe           CandleCache
	snapshot       snapshotCache
}

func NewClient(client *http.Client) *Client {
	c := &Client{http: client}
	c.Primary.entries = make(map[Range]cachedCandles)
	c.cboe.entries = make(map[Range]cachedCandles)
	c.Yahoo.entries = make(map[Range]cachedCandles)
	return c
}

func NewRange(symbol, from, to string) Range { return Range{symbol, from, to} }
