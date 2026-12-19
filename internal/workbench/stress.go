package workbench

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"net/http"
	"strconv"
	"time"

	"huikan/internal/optionpricing"
)

type stressPoint struct {
	Spot    float64            `json:"spot"`
	Change  float64            `json:"change"`
	Total   float64            `json:"total"`
	Invalid string             `json:"invalid,omitempty"`
	Settled float64            `json:"settled,omitempty"`
	Groups  map[string]float64 `json:"groups"`
}

type accountStress struct {
	stressBook
	Target  string         `json:"target"`
	Date    string         `json:"date"`
	Spot    float64        `json:"spot,omitempty"`
	Source  string         `json:"source,omitempty"`
	NAV     *float64       `json:"nav,omitempty"`
	Covered int            `json:"covered"`
	Base    float64        `json:"base"`
	Columns []stressColumn `json:"columns,omitempty"`
	Points  []stressPoint  `json:"points"`
	Message string         `json:"message,omitempty"`
}

func (s *service) stressSnapshot(ctx context.Context, account, currency, target string) (accountStress, error) {
	result := accountStress{Target: target, Points: []stressPoint{}, stressBook: stressBook{Contracts: []stressContract{}, Unknown: []string{}}}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer tx.Rollback()
	snapshots, err := readPMCCPositionDays(ctx, tx, target)
	if err != nil {
		return result, err
	}
	day, exists := snapshots[account]
	if !exists {
		result.Message = "尚无日终持仓快照，请同步持仓"
		return result, nil
	}
	result.Date = day.Date
	result.stressBook, err = readStressBook(ctx, tx, day)
	if err != nil {
		return result, err
	}
	if currency == "USD" {
		var nav float64
		err = tx.QueryRowContext(ctx, "SELECT nav FROM ibkr_daily_nav WHERE account=? AND report_date=? AND currency='USD'", account, day.Date).Scan(&nav)
		if err == nil && finite(nav) {
			result.NAV = &nav
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return result, err
		}
	}
	if len(result.Contracts) == 0 {
		result.Message = "快照中没有未平仓 SPY 期权"
		if len(result.Unknown) > 0 {
			result.Message = "尚有合约标的待核对，请补齐历史成交"
		}
	}
	return result, tx.Commit()
}

type stressModel struct {
	option       optionpricing.Option
	iv, baseline float64
	expiryDays   int
}

func (c *stressContract) calibrate(date string, spot float64) (stressModel, error) {
	expiry, _ := time.Parse(time.DateOnly, c.Expiry)
	day, _ := time.Parse(time.DateOnly, date)
	option := optionpricing.Option{
		Put: c.Right == "P", American: true, Strike: c.Strike,
		Years: expiry.Sub(day).Hours() / (24 * 365),
		Rate:  riskScenarioRate, DividendYield: riskScenarioYield,
	}
	mark := *c.Mark
	iv, err := option.ImpliedVolatility(spot, mark)
	if err != nil {
		return stressModel{}, err
	}
	baseline := option.Price(spot, iv)
	if iv <= 0 || !finite(baseline) || math.Abs(baseline-mark) > .005 {
		return stressModel{}, errors.New("无法可靠反推隐含波动率")
	}
	return stressModel{option, iv, baseline, int(expiry.Sub(day).Hours() / 24)}, nil
}

func (c *stressContract) reprice(model stressModel, points []stressPoint) error {
	mark := *c.Mark
	prices := make([]float64, len(points))
	changes := make([]float64, len(points))
	for i, p := range points {
		delta := model.option.Price(p.Spot, model.iv) - model.baseline
		prices[i] = mark + delta
		if !finite(prices[i]) || prices[i] < -.005 {
			return errors.New("情景价格无效")
		}
		prices[i] = max(0, prices[i])
		changes[i] = (prices[i] - mark) * c.Quantity * c.Multiplier
		if !finite(changes[i]) {
			return errors.New("情景金额无效")
		}
	}
	c.Prices, c.Changes = prices, changes
	return nil
}

func (a *accountStress) calculate(ctx context.Context, span float64, grid heatRequest) error {
	const halfSteps = 10
	for i := -halfSteps; i <= halfSteps; i++ {
		a.Points = append(a.Points, stressPoint{Spot: a.Spot + span*float64(i)/halfSteps, Groups: map[string]float64{"Long Call": 0, "Short Call": 0, "Long Put": 0, "Short Put": 0}})
	}
	models := make([]stressModel, len(a.Contracts))
	for i := range a.Contracts {
		if err := ctx.Err(); err != nil {
			return err
		}
		c := &a.Contracts[i]
		if c.Reason != "" {
			continue
		}
		model, err := c.calibrate(a.Date, a.Spot)
		if err == nil {
			err = c.reprice(model, a.Points)
		}
		if err != nil {
			c.Reason = err.Error()
			continue
		}
		models[i] = model
		v := model.option.Valuation(a.Spot, model.iv)
		// Fixed shocks remain comparable even when the displayed range is narrower.
		shock := func(factor float64) float64 {
			return max(-*c.Mark, model.option.Price(a.Spot*factor, model.iv)-model.baseline)
		}
		u := stressUnit{Delta: v.Delta, Theta: v.Theta, Down: shock(.9), Up: shock(1.1)}
		if finite(u.Delta) && finite(u.Theta) && finite(u.Down) && finite(u.Up) {
			c.Unit = &u
		}
		a.Covered++
		a.Base += *c.Mark * c.Quantity * c.Multiplier
		for j, change := range c.Changes {
			a.Points[j].Change += change
			a.Points[j].Groups[c.group()] += change
		}
	}
	if a.Covered == 0 {
		a.Points = nil
		a.Message = "已识别的 SPY 期权均无法估值，请核对合约明细"
	}
	for i := range a.Points {
		a.Points[i].Total = a.Base + a.Points[i].Change
	}
	if grid.days > 0 && a.Covered > 0 {
		return a.project(ctx, models, grid)
	}
	return nil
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
	if account == "" || !navCurrencyCode.MatchString(currency) {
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
	result, err := s.stressSnapshot(r.Context(), account, currency, pmccTargetDate())
	if err != nil {
		writeError(w, 500, "读取期权持仓与历史成交失败")
		return
	}
	if len(result.Contracts) > 0 {
		result.Spot, result.Source, err = s.pmccScenarioSpot(r, "SPY", result.Date)
		if err != nil {
			result.Message = "缺少 " + result.Date + " 的 SPY 收盘价，待行情补齐后刷新"
		} else {
			span := radius
			if !q.Has("amount") {
				span *= result.Spot
			}
			if span >= result.Spot || result.Spot-span/10 == result.Spot {
				writeError(w, 400, "请调整范围，最低目标价须大于零且各点可区分")
				return
			}
			if err := result.calculate(r.Context(), span, grid); err != nil {
				return
			}
		}
	}
	writeJSON(w, 200, result)
}
