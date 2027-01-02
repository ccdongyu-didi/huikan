package workbench

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"huikan/internal/calendar"
	"huikan/internal/optionpricing"
	"huikan/internal/positions"
)

const pmccScenarioSteps = 10

type pmccScenarioRequest struct {
	StrategyID    int64    `json:"strategyId"`
	SnapshotDate  string   `json:"snapshotDate"`
	Spot          *float64 `json:"spot,omitempty"`
	Range         *float64 `json:"range,omitempty"`
	Amount        *float64 `json:"amount,omitempty"`
	Rate          *float64 `json:"rate,omitempty"`
	DividendYield *float64 `json:"dividendYield,omitempty"`
	Style         string   `json:"style,omitempty"`
}

type pmccScenarioPoint struct {
	Move        float64            `json:"move"`
	PriceChange float64            `json:"priceChange"`
	Spot        float64            `json:"spot"`
	LongDelta   float64            `json:"longDelta"`  // Change in long-leg P&L.
	ShortDelta  float64            `json:"shortDelta"` // Change in short-leg P&L.
	Change      float64            `json:"change"`
	Total       float64            `json:"total"`
	Greeks      pmccScenarioGreeks `json:"greeks"`
}

type pmccGreeks struct {
	Delta float64 `json:"delta"`
	Theta float64 `json:"theta"`
}

type pmccScenarioGreeks struct {
	Long  pmccGreeks `json:"long"`
	Short pmccGreeks `json:"short"`
	Net   pmccGreeks `json:"net"`
}

type pmccScenarioReport struct {
	StrategyID    int64               `json:"strategyId"`
	Asset         string              `json:"asset"`
	Date          string              `json:"date"`
	Source        string              `json:"source"`
	BasePrice     float64             `json:"basePrice"`
	BaseTotal     float64             `json:"baseTotal"`
	Rate          float64             `json:"rate"`
	DividendYield float64             `json:"dividendYield"`
	Style         string              `json:"style"`
	Points        []pmccScenarioPoint `json:"points"`
}

type pmccScenarioPosition struct {
	pmccStatus
	Asset string
}

func readPMCCScenarioPosition(ctx context.Context, tx *sql.Tx, archiveKey string, id int64, date string) (pmccScenarioPosition, error) {
	var payload string
	if err := tx.QueryRowContext(ctx, "SELECT payload FROM pmcc_strategies WHERE id=?", id).Scan(&payload); err != nil {
		return pmccScenarioPosition{}, err
	}
	var strategy pmccStrategy
	if err := json.Unmarshal([]byte(payload), &strategy); err != nil {
		return pmccScenarioPosition{}, err
	}
	strategy.ID = id
	legs, err := readPMCCLegs(ctx, tx, archiveKey)
	if err != nil {
		return pmccScenarioPosition{}, err
	}
	snapshots, err := positions.LatestByAccount(ctx, tx, date)
	if err != nil {
		return pmccScenarioPosition{}, err
	}
	status := pmccWorkbenchStatuses([]pmccStrategy{strategy}, legs, snapshots, date)[id]
	position := pmccScenarioPosition{pmccStatus: status}
	if len(status.Holdings) > 0 {
		for _, leg := range legs {
			if leg.ID == status.Holdings[0].ID {
				position.Asset = leg.Asset
				break
			}
		}
	}
	return position, nil
}

func pmccScenarioPositionsAvailable(position pmccScenarioPosition, date string) error {
	if len(position.Holdings) == 0 {
		return errors.New("该策略暂无可用于测算的期权持仓")
	}
	if position.SnapshotDate != date || position.Total == nil {
		return errors.New("请先核对当前交易日的持仓、报价与结算记录，再计算价格情景")
	}
	return nil
}

func pmccScenarioAssumption(value *float64, fallback, lower, upper float64) (float64, bool) {
	if value == nil {
		return fallback, true
	}
	return *value, finite(*value) && *value >= lower && *value <= upper
}

func (s *service) handlePMCCScenario(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if r.Header.Get("X-PMCC") != "1" {
		writeError(w, http.StatusBadRequest, "请通过 PMCC 工作台计算价格情景")
		return
	}
	var args pmccScenarioRequest
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&args); err != nil || !errors.Is(decoder.Decode(&struct{}{}), io.EOF) || args.StrategyID <= 0 {
		writeError(w, http.StatusBadRequest, "请选择策略并填写有效的情景参数")
		return
	}

	now := quotes.Now()
	target := calendar.CompletedSession(now)
	shock, validShock := pmccScenarioAssumption(args.Range, .10, .01, .50)
	if args.Amount != nil && (args.Range != nil || !finite(*args.Amount) || *args.Amount < .01) {
		writeError(w, http.StatusBadRequest, "请选择一种涨跌范围单位，美元涨跌额至少为 $0.01")
		return
	}
	rate, validRate := pmccScenarioAssumption(args.Rate, .04, -.05, .30)
	yield, validYield := pmccScenarioAssumption(args.DividendYield, .01, 0, .20)
	if !validShock || !validRate || !validYield ||
		(args.Style != "" && args.Style != "american" && args.Style != "european") ||
		(args.Spot != nil && (!finite(*args.Spot) || *args.Spot < .01 || *args.Spot > 1e7)) {
		writeError(w, http.StatusBadRequest, "请核对情景幅度、标的价格、期权类型、利率和股息率")
		return
	}

	archiveKey := s.ingest().TradeArchiveKey(r.Context())
	tx, err := s.db.BeginTx(r.Context(), nil)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取策略")
		return
	}
	defer tx.Rollback()
	position, err := readPMCCScenarioPosition(r.Context(), tx, archiveKey, args.StrategyID, target)
	if errors.Is(err, sql.ErrNoRows) {
		writeError(w, http.StatusNotFound, "该策略档案不存在")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 PMCC 持仓与日终报价")
		return
	}
	if err := tx.Commit(); err != nil {
		writeError(w, http.StatusInternalServerError, "无法读取 PMCC 持仓与日终报价")
		return
	}
	baseline := position.SnapshotDate
	if baseline != "" && args.SnapshotDate != baseline {
		writeError(w, http.StatusConflict, "持仓快照已更新，请重新打开 PMCC 后测算")
		return
	}
	if err := pmccScenarioPositionsAvailable(position, baseline); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}

	style := args.Style
	symbol := strings.ToUpper(position.Asset)
	if style == "" {
		style = optionpricing.DefaultStyle(symbol)
	}
	var spot float64
	source := "手工同日报价"
	if args.Spot != nil {
		spot = *args.Spot
	} else {
		spot, source, err = s.pmccScenarioSpot(r, symbol, baseline, now)
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error()+"，请手填同一美东交易日的标的价后重算")
			return
		}
	}
	span := spot * shock
	if args.Amount != nil {
		span = *args.Amount
		if span >= spot {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("涨跌额须小于标的基准价 $%.2f，确保下行情景的标的价大于零", spot))
			return
		}
	}
	points, err := calculatePMCCScenario(spot, span, rate, yield, style == "american", position)
	if err != nil {
		writeError(w, http.StatusUnprocessableEntity, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, pmccScenarioReport{
		StrategyID: args.StrategyID, Asset: symbol, Date: baseline, Source: source, BasePrice: spot,
		BaseTotal: *position.Total, Rate: rate, DividendYield: yield, Style: style, Points: points,
	})
}

func (s *service) pmccScenarioSpot(r *http.Request, symbol, date string, now time.Time) (float64, string, error) {
	if s.demo && symbol == "SPY" {
		return 640, "测试空间模拟收盘价", nil
	}
	q, err := s.marketStore().LookupClose(r.Context(), r.Context(), symbol, date, now)
	if q.Stale {
		q.Source += "（过期回用）"
	}
	if q.Persistence == "failed" {
		q.Source += "（本次行情未保存）"
	}
	return q.Price, q.Source, err
}

func calculatePMCCScenario(spot, span, rate, yield float64, american bool, position pmccScenarioPosition) ([]pmccScenarioPoint, error) {
	type quoteKey struct{ strike, years, mark float64 }
	type quote struct {
		call                       optionpricing.Call
		iv, modelBase, long, short float64
	}
	index := make(map[quoteKey]int)
	quotes := make([]quote, 0, len(position.Holdings))
	for _, holding := range position.Holdings {
		if holding.Mark == nil || !finite(*holding.Mark) || holding.Days <= 0 || holding.Days > 3650 ||
			holding.Strike <= 0 || !finite(holding.Strike) || holding.Quantity <= 0 {
			return nil, errors.New("存在缺少日终定价数据或已到期的持仓，请先核对")
		}
		years := float64(holding.Days) / 365
		key := quoteKey{holding.Strike, years, *holding.Mark}
		i, found := index[key]
		if !found {
			call := optionpricing.Call{
				Strike: holding.Strike, Years: years, Rate: rate, DividendYield: yield, American: american,
			}
			volatility, err := call.ImpliedVolatility(spot, *holding.Mark)
			if err != nil {
				return nil, fmt.Errorf("%s Call %.2f · %w", holding.Expiration, holding.Strike, err)
			}
			i = len(quotes)
			index[key] = i
			quotes = append(quotes, quote{call: call, iv: volatility, modelBase: call.Price(spot, volatility)})
		}
		if holding.Side == "long" {
			quotes[i].long += holding.Quantity * holding.Multiplier
		} else {
			quotes[i].short += holding.Quantity * holding.Multiplier
		}
	}

	points := make([]pmccScenarioPoint, 0, 2*pmccScenarioSteps+1)
	for step := -pmccScenarioSteps; step <= pmccScenarioSteps; step++ {
		priceChange := span * (float64(step) / pmccScenarioSteps)
		point := pmccScenarioPoint{Move: priceChange / spot, Spot: spot + priceChange, PriceChange: priceChange}
		for _, quote := range quotes {
			value := quote.call.Valuation(point.Spot, quote.iv)
			if step != 0 {
				change := value.Price - quote.modelBase
				point.LongDelta += change * quote.long
				point.ShortDelta -= change * quote.short
			}
			point.Greeks.Long.Delta += value.Delta * quote.long
			point.Greeks.Long.Theta += value.Theta * quote.long
			point.Greeks.Short.Delta -= value.Delta * quote.short
			point.Greeks.Short.Theta -= value.Theta * quote.short
		}
		point.Greeks.Net = pmccGreeks{
			Delta: point.Greeks.Long.Delta + point.Greeks.Short.Delta,
			Theta: point.Greeks.Long.Theta + point.Greeks.Short.Theta,
		}
		point.Change = point.LongDelta + point.ShortDelta
		point.Total = *position.Total + point.Change
		points = append(points, point)
	}
	return points, nil
}
