package market

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"huikan/internal/calendar"
)

type VIXClose struct {
	AsOf  string
	Value float64
}

type snapshotCache struct {
	sync.Mutex
	checked    time.Time
	vix        []VIXClose
	vixStale   bool
	candles    []Candle
	priceStale bool
}

// Snapshot fetches only the SPY and VIX series used by LEAPS.
func (c *Client) Snapshot(parent context.Context) ([]VIXClose, bool, []Candle, bool) {
	snap := &c.snapshot
	snap.Lock()
	defer snap.Unlock()
	now := time.Now().UTC()
	ttl := 10 * time.Minute
	if len(snap.vix) == 0 || snap.vixStale || snap.priceStale || len(snap.candles) == 0 || snap.candles[len(snap.candles)-1].Date < calendar.CompletedSession(now) {
		ttl = 30 * time.Second
	}
	if now.Sub(snap.checked) < ttl {
		return snap.vix, snap.vixStale, snap.candles, snap.priceStale
	}
	type candleUpdate struct {
		candles []Candle
		stale   bool
	}
	priceResult := make(chan candleUpdate, 1)
	go func() {
		key := RecentSPY(now)
		candles, stale, err := c.Candles(parent, key, now)
		if err != nil {
			log.Printf("load market signal SPY candles: %v", err)
		}
		priceResult <- candleUpdate{candles, stale}
	}()

	vix, err := c.loadVIX(parent)
	if err != nil {
		log.Printf("load VIX: %v", err)
		snap.vixStale = len(snap.vix) > 0
	} else {
		snap.vix, snap.vixStale = vix, false
	}
	price := <-priceResult
	snap.candles, snap.priceStale = price.candles, price.stale
	snap.checked = time.Now()
	return snap.vix, snap.vixStale, snap.candles, snap.priceStale
}

func RecentSPY(now time.Time) Range {
	return Range{"SPY", now.AddDate(0, -13, 0).Format(time.DateOnly), calendar.CompletedSession(now)}
}

func (c *Client) loadVIX(ctx context.Context) ([]VIXClose, error) {
	const url = "https://cdn-api.cboe.com/api/global/us_indices/daily_prices/VIX_History.csv"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "text/csv, text/plain, */*")
	request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", response.StatusCode)
	}
	return readVIX(io.LimitReader(response.Body, 2<<20))
}

func readVIX(source io.Reader) ([]VIXClose, error) {
	reader := csv.NewReader(source)
	header, err := reader.Read()
	if err != nil || len(header) < 5 || header[0] != "DATE" || header[4] != "CLOSE" {
		return nil, errors.New("invalid Cboe CSV header")
	}
	byDate := make(map[string]float64)
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		date, dateErr := time.Parse("01/02/2006", record[0])
		value, valueErr := strconv.ParseFloat(record[4], 64)
		if dateErr != nil || valueErr != nil || value <= 0 || !finite(value) {
			continue
		}
		byDate[date.Format(time.DateOnly)] = value
	}
	if len(byDate) == 0 {
		return nil, errors.New("no VIX closing prices")
	}
	history := make([]VIXClose, 0, len(byDate))
	for date, value := range byDate {
		history = append(history, VIXClose{AsOf: date, Value: value})
	}
	slices.SortFunc(history, func(a, b VIXClose) int { return strings.Compare(a.AsOf, b.AsOf) })
	return history, nil
}
