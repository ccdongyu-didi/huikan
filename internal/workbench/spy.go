package workbench

import (
	"math"
	"net/http"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/market"
)

type spyCandle = market.Candle

func serveSPYHistory(w http.ResponseWriter, r *http.Request) {
	serveMarketCandles(w, r, "SPY")
}

func serveMarketCandles(w http.ResponseWriter, r *http.Request, symbol string) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	query := r.URL.Query()
	withSessions := query.Get("sessions") == "1"
	if symbol == "" {
		symbol = strings.ToUpper(strings.TrimSpace(query.Get("symbol")))
	}
	if !market.ValidSymbol(symbol) {
		writeError(w, http.StatusBadRequest, "请输入有效的美股标的代码")
		return
	}
	now := quotes.Now()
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
	req := market.NewRange(symbol, from.Format(time.DateOnly), to.Format(time.DateOnly))
	var candles []spyCandle
	var source string
	var stale bool
	last := calendar.CompletedSession(now)
	display := max(req.From, query.Get("from"))
	dates := calendar.Sessions(display, min(req.To, last))
	var coverage market.Coverage
	// Journal previews in the demo space stay local. Its dedicated market chart
	// still accepts other symbols and uses the original market sources.
	if u, _ := r.Context().Value(workspaceIdentity{}).(identity); guestRequest(r) || (u.Demo && withSessions) {
		source = "模拟日线"
		candles = guestCandles(req, calendar.CompletedSession(now))
		if candles == nil {
			writeError(w, 400, "请选择模拟交易中的标的")
			return
		}
		origins := map[string]market.Origin{}
		for _, date := range dates {
			origins[date] = market.Origin{Source: source}
		}
		coverage = market.Summarize(dates, origins, nil)
		if len(dates) == 0 {
			candles = []spyCandle{}
		}
	} else {
		result := quotes.Chart(r.Context(), req, display, now)
		candles, source, stale, coverage = result.Candles, result.Source, result.Stale, result.Coverage
		if err := result.ChartError(); err != nil {
			payload := map[string]any{"error": err.Error(), "reason": result.Failure, "coverage": coverage}
			if coverage.RetryAt != "" {
				payload["retryAt"] = coverage.RetryAt
			}
			writeJSON(w, http.StatusBadGateway, payload)
			return
		}
	}
	var missingSession string
	if display <= last && last <= req.To && coverage.ByDate[last].Source == "" {
		missingSession = last
	}
	payload := map[string]any{"symbol": symbol, "source": source, "candles": candles, "stale": stale, "coverage": coverage}
	if missingSession != "" {
		payload["missingSession"] = missingSession
	}
	if withSessions {
		payload["sessions"] = dates
	}
	writeJSON(w, http.StatusOK, payload)
}

// Anchor the sample chart to the demo valuation. Overlapping date ranges
// must show the same OHLC values, without making any public quote requests.
func guestCandles(req market.Range, latest string) []spyCandle {
	base := map[string]float64{"SPY": 640, "QQQ": 580, "AAPL": 250, "MSFT": 480}[req.Symbol]
	if base == 0 {
		return nil
	}
	end, _ := time.Parse(time.DateOnly, latest)
	dates := calendar.Sessions(req.From, min(req.To, latest))
	candles := make([]spyCandle, 0, len(dates))
	price := func(x float64) float64 {
		return math.Round(base*100*(1+0.034*math.Sin(x/13)+0.012*math.Sin(x/3)+0.006*math.Sin(1.7*x))) / 100
	}
	for _, date := range dates {
		day, _ := time.Parse(time.DateOnly, date)
		x := day.Sub(end).Hours() / 24
		open, close := price(x-0.8), price(x)
		wick := math.Round(base*(0.4+0.2*math.Cos(x))) / 100
		candles = append(candles, spyCandle{Date: date, Open: open, Close: close, High: max(open, close) + wick, Low: min(open, close) - wick})
	}
	return candles
}
