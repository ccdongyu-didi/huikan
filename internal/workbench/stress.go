package workbench

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	accounts "huikan/internal/account"
	"huikan/internal/market"
	"huikan/internal/risk"
	"huikan/internal/riskapp"
)

type accountStress = risk.Stress
type stressBook = risk.Book

func (s *service) valuation() riskapp.Service {
	return riskapp.Service{Queries: s.queries(), Close: s.stressSpot}
}

func (s *service) stressSpot(ctx, network context.Context, symbol, date string) (float64, string, error) {
	if s.demo && symbol == "SPY" {
		// The demo 650 call is fictional and must not be calibrated against live quotes.
		return 640, "测试空间模拟收盘价", nil
	}
	return s.marketStore().SessionClose(ctx, network, symbol, date)
}

func (s *service) handleAccountStress(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	q := r.URL.Query()
	account, currency := q.Get("account"), q.Get("currency")
	if currency == "" {
		currency = "USD"
	}
	if account == "" || !accounts.ValidCurrency(currency) {
		writeError(w, 400, "请选择有效账户和币种")
		return
	}
	radius := .10
	if q.Has("range") || q.Has("amount") {
		if len(q["range"])+len(q["amount"]) != 1 {
			writeError(w, 400, "请选择一种涨跌单位")
			return
		}
		input := q.Get("range")
		if q.Has("amount") {
			input = q.Get("amount")
		}
		var err error
		radius, err = strconv.ParseFloat(input, 64)
		if err != nil || !finite(radius) || radius <= 0 || (q.Has("range") && radius >= 1) {
			writeError(w, 400, "涨跌范围须大于零且小于基准价的 100%")
			return
		}
	}
	grid, err := parseHeatRequest(q, &radius)
	if err != nil {
		writeError(w, 400, err.Error())
		return
	}
	symbol := strings.ToUpper(strings.TrimSpace(q.Get("symbol")))
	if q.Has("symbol") && (len(q["symbol"]) != 1 || !market.ValidSymbol(symbol)) {
		writeError(w, 400, "请选择有效的持仓标的")
		return
	}
	result, err := s.valuation().Stress(r.Context(), account, currency, latestCompletedSession(), symbol, radius, q.Has("amount"), grid)
	if err != nil {
		if errors.Is(err, risk.ErrSpan) {
			writeError(w, 400, err.Error())
		} else if r.Context().Err() == nil {
			writeError(w, 500, "读取期权持仓与历史成交失败")
		}
		return
	}

	writeJSON(w, 200, result)
}
