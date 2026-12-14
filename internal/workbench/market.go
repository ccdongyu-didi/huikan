package workbench

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"huikan/internal/leaps"
)

type marketReading struct {
	Value    float64   `json:"value"`
	Previous *float64  `json:"previous,omitempty"`
	AsOf     string    `json:"asOf"`
	Rating   string    `json:"rating,omitempty"`
	Target   []float64 `json:"target,omitempty"`
	Stale    bool      `json:"stale,omitempty"`
	history  []marketReading
}

type marketFeed struct {
	key    string
	url    string
	decode func(io.Reader) (marketReading, error)
}

var marketSnapshot struct {
	sync.Mutex
	readings   map[string]marketReading
	checked    time.Time
	signals    marketSignalReport
	history    marketSignalHistory
	candles    []spyCandle
	priceStale bool
}

var snapshotHTTP = &http.Client{
	Timeout: 12 * time.Second,
	Transport: &http.Transport{
		Proxy:             http.ProxyFromEnvironment,
		DialContext:       (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
		ForceAttemptHTTP2: true,
	},
}

func serveMarketSnapshot(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}

	readings, signals, _, _, _ := loadMarketSnapshot(r)
	writeMarketSnapshot(w, readings, signals)
}

func serveMarketSignalHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	_, _, history, _, _ := loadMarketSnapshot(r)
	writeJSON(w, http.StatusOK, history)
}

func loadMarketSnapshot(r *http.Request) (map[string]marketReading, marketSignalReport, marketSignalHistory, []spyCandle, bool) {
	marketSnapshot.Lock()
	defer marketSnapshot.Unlock()
	cacheAge := 10 * time.Minute
	if len(marketSnapshot.readings) < 3 || marketSnapshot.signals.Price == nil || marketSnapshot.signals.Price.Stale {
		cacheAge = 30 * time.Second
	}
	for _, reading := range marketSnapshot.readings {
		if reading.Stale {
			cacheAge = 30 * time.Second
			break
		}
	}
	if marketSnapshot.readings != nil && time.Since(marketSnapshot.checked) < cacheAge {
		return marketSnapshot.readings, marketSnapshot.signals, marketSnapshot.history, marketSnapshot.candles, marketSnapshot.priceStale
	}

	now := time.Now().UTC()
	type candleUpdate struct {
		candles []spyCandle
		stale   bool
	}
	priceResult := make(chan candleUpdate, 1)
	go func() {
		key := marketSPYCandleRequest(now)
		candles, stale, err := getMarketCandles(r, key, now)
		if err != nil {
			log.Printf("load market signal SPY candles: %v", err)
		}
		priceResult <- candleUpdate{candles, stale}
	}()
	feeds := []marketFeed{
		{"fearGreed", "https://production.dataviz.cnn.io/index/fearandgreed/graphdata/" + time.Now().UTC().AddDate(0, 0, -1).Format(time.DateOnly), readFearGreed},
		{"vix", "https://cdn-api.cboe.com/api/global/us_indices/daily_prices/VIX_History.csv", readVIX},
		{"effr", "https://markets.newyorkfed.org/api/rates/unsecured/effr/last/2.json", readEFFR},
	}
	type update struct {
		key     string
		reading marketReading
		err     error
	}
	results := make(chan update, len(feeds))
	for _, feed := range feeds {
		go func(feed marketFeed) {
			reading, err := loadMarketFeed(r.Context(), feed)
			results <- update{feed.key, reading, err}
		}(feed)
	}
	readings := make(map[string]marketReading, len(feeds))
	for range feeds {
		result := <-results
		if result.err == nil {
			readings[result.key] = result.reading
			continue
		}
		log.Printf("load market indicator %s: %v", result.key, result.err)
		if previous, exists := marketSnapshot.readings[result.key]; exists {
			previous.Stale = true
			readings[result.key] = previous
		}
	}
	price := <-priceResult
	recentVIX := readings["vix"]
	recentVIX.history = recentVIX.history[max(0, len(recentVIX.history)-350):]
	signals, history := calculateMarketSignals(price.candles, price.stale, recentVIX, completedMarketDate(now))
	marketSnapshot.readings, marketSnapshot.checked = readings, time.Now()
	marketSnapshot.signals, marketSnapshot.history = signals, history
	marketSnapshot.candles, marketSnapshot.priceStale = price.candles, price.stale
	return readings, signals, history, price.candles, price.stale
}

func marketSPYCandleRequest(now time.Time) candleRequest {
	return candleRequest{"SPY", now.AddDate(0, -13, 0).Format(time.DateOnly), leaps.CompletedSession(now)}
}

func writeMarketSnapshot(w http.ResponseWriter, readings map[string]marketReading, signals marketSignalReport) {
	payload := make(map[string]any, len(readings)+1)
	for key, value := range readings {
		payload[key] = value
	}
	payload["signals"] = signals
	writeJSON(w, http.StatusOK, payload)
}

func loadMarketFeed(ctx context.Context, feed marketFeed) (marketReading, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, feed.url, nil)
	if err != nil {
		return marketReading{}, err
	}
	request.Header.Set("Accept", "application/json, text/plain, */*")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	if feed.key == "fearGreed" {
		request.Header.Set("Referer", "https://www.cnn.com/")
		request.Header.Set("Origin", "https://www.cnn.com")
	}
	response, err := snapshotHTTP.Do(request)
	if err != nil {
		return marketReading{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return marketReading{}, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return feed.decode(io.LimitReader(response.Body, 2<<20))
}

func readFearGreed(source io.Reader) (marketReading, error) {
	var payload struct {
		Index struct {
			Score     *float64
			Rating    string
			Timestamp time.Time
			Previous  *float64 `json:"previous_close"`
		} `json:"fear_and_greed"`
	}
	if err := json.NewDecoder(source).Decode(&payload); err != nil {
		return marketReading{}, err
	}
	index := payload.Index
	if index.Score == nil || *index.Score < 0 || *index.Score > 100 || index.Timestamp.IsZero() {
		return marketReading{}, errors.New("invalid CNN index")
	}
	if index.Previous != nil && (*index.Previous < 0 || *index.Previous > 100) {
		index.Previous = nil
	}
	return marketReading{Value: *index.Score, Previous: index.Previous, Rating: index.Rating, AsOf: index.Timestamp.Format(time.RFC3339)}, nil
}

func readVIX(source io.Reader) (marketReading, error) {
	reader := csv.NewReader(source)
	header, err := reader.Read()
	if err != nil || len(header) < 5 || header[0] != "DATE" || header[4] != "CLOSE" {
		return marketReading{}, errors.New("invalid Cboe CSV header")
	}
	byDate := make(map[string]float64)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return marketReading{}, err
		}
		date, dateErr := time.Parse("01/02/2006", record[0])
		value, valueErr := strconv.ParseFloat(record[4], 64)
		if dateErr != nil || valueErr != nil || value <= 0 || !finite(value) {
			continue
		}
		byDate[date.Format(time.DateOnly)] = value
	}
	if len(byDate) == 0 {
		return marketReading{}, errors.New("no VIX closing prices")
	}
	history := make([]marketReading, 0, len(byDate))
	for date, value := range byDate {
		history = append(history, marketReading{AsOf: date, Value: value})
	}
	slices.SortFunc(history, func(a, b marketReading) int { return strings.Compare(a.AsOf, b.AsOf) })
	latest := history[len(history)-1]
	latest.history = history
	if len(history) > 1 {
		latest.Previous = &history[len(history)-2].Value
	}
	return latest, nil
}

func readEFFR(source io.Reader) (marketReading, error) {
	var payload struct {
		RefRates []struct {
			EffectiveDate  string
			PercentRate    *float64
			TargetRateFrom *float64
			TargetRateTo   *float64
		}
	}
	if err := json.NewDecoder(source).Decode(&payload); err != nil {
		return marketReading{}, err
	}
	var latest marketReading
	for _, rate := range payload.RefRates {
		if _, err := time.Parse(time.DateOnly, rate.EffectiveDate); err != nil || rate.PercentRate == nil || rate.EffectiveDate <= latest.AsOf {
			continue
		}
		latest = marketReading{AsOf: rate.EffectiveDate, Value: *rate.PercentRate}
		if rate.TargetRateFrom != nil && rate.TargetRateTo != nil && *rate.TargetRateFrom <= *rate.TargetRateTo {
			latest.Target = []float64{*rate.TargetRateFrom, *rate.TargetRateTo}
		}
	}
	if latest.AsOf == "" {
		return marketReading{}, errors.New("no effective federal funds rate")
	}
	return latest, nil
}
