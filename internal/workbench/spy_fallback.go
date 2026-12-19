package workbench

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
	"sync"
	"time"

	"huikan/internal/leaps"
)

var spyFallbackCache struct {
	sync.Mutex
	key   candleRequest
	entry cachedCandles
}

func getSPYFallbackCandles(ctx context.Context, key candleRequest) ([]spyCandle, error) {
	spyFallbackCache.Lock()
	entry, cached := spyFallbackCache.entry, spyFallbackCache.key == key
	spyFallbackCache.Unlock()
	if cached && time.Since(entry.fetched) < 10*time.Minute {
		return entry.candles, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	client, closeClient := marketDataHTTP(ctx)
	defer closeClient()
	// The feed's end boundary is exclusive. Start and end encompass full US sessions.
	from, err := time.Parse(time.DateOnly, key.from)
	if err != nil {
		return nil, err
	}
	to, err := time.Parse(time.DateOnly, key.to)
	if err != nil {
		return nil, err
	}
	query := url.Values{
		"period1":  {strconv.FormatInt(from.Unix(), 10)},
		"period2":  {strconv.FormatInt(to.AddDate(0, 0, 1).Unix(), 10)},
		"interval": {"1d"},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://query1.finance.yahoo.com/v8/finance/chart/SPY?"+query.Encode(), nil)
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
		return nil, fmt.Errorf("Yahoo Finance HTTP %d", response.StatusCode)
	}
	candles, err := readSPYFallbackCloses(io.LimitReader(response.Body, 1<<20), key)
	if err != nil {
		return nil, err
	}
	spyFallbackCache.Lock()
	spyFallbackCache.key = key
	spyFallbackCache.entry = cachedCandles{candles, time.Now()}
	spyFallbackCache.Unlock()
	return candles, nil
}

func readSPYFallbackCloses(reader io.Reader, key candleRequest) ([]spyCandle, error) {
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
		return nil, errors.New("missing Yahoo Finance SPY history")
	}
	result := payload.Chart.Result[0]
	if result.Meta.Symbol != "SPY" || result.Meta.Currency != "USD" || result.Meta.DataGranularity != "1d" ||
		len(result.Indicators.Quote) != 1 || len(result.Indicators.Quote[0].Close) != len(result.Timestamp) {
		return nil, errors.New("invalid Yahoo Finance SPY daily quote")
	}
	// US daily quotes are stamped at the session open, on the same calendar date in UTC.
	quote := result.Indicators.Quote[0]
	candles := make([]spyCandle, 0, len(quote.Close))
	for i, timestamp := range result.Timestamp {
		date, close := time.Unix(timestamp, 0).UTC().Format(time.DateOnly), quote.Close[i]
		if date < key.from || date > key.to || !leaps.IsSession(date) || close == nil || !finite(*close) || *close <= 0 {
			continue
		}
		candles = append(candles, spyCandle{
			Date: date, Close: *close,
			Open: yahooDailyPrice(quote.Open, i), High: yahooDailyPrice(quote.High, i), Low: yahooDailyPrice(quote.Low, i),
		})
	}
	if len(candles) == 0 {
		return nil, errors.New("no usable Yahoo Finance SPY closes")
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
