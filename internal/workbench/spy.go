package workbench

import (
	"log"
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
	if symbol == "" {
		symbol = strings.ToUpper(strings.TrimSpace(query.Get("symbol")))
	}
	if !market.ValidSymbol(symbol) {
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
	req := market.NewRange(symbol, from.Format(time.DateOnly), to.Format(time.DateOnly))
	candles, source, stale, err := quotes.ChartCandles(r.Context(), req, now)
	if err != nil {
		log.Printf("load %s daily candles: %v", symbol, err)
		writeError(w, http.StatusBadGateway, "暂时无法获取 "+symbol+" 日线，请检查标的或稍后重试")
		return
	}
	var missingSession string
	if last := calendar.CompletedSession(now); req.From <= last && last <= req.To && (len(candles) == 0 || candles[len(candles)-1].Date < last) {
		missingSession = last
	}
	writeJSON(w, http.StatusOK, struct {
		Symbol         string      `json:"symbol"`
		Source         string      `json:"source"`
		Candles        []spyCandle `json:"candles"`
		Stale          bool        `json:"stale"`
		MissingSession string      `json:"missingSession,omitempty"`
	}{symbol, source, candles, stale, missingSession})
}
