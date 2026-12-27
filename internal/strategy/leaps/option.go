package leaps

import (
	"errors"
	"math"
	"strings"
	"time"

	"huikan/internal/calendar"
)

type OptionInputs struct {
	Spot       float64   `json:"spot"`
	AsOf       time.Time `json:"asOf"`
	Mode       string    `json:"mode"`
	ExpirySpot *float64  `json:"expirySpot,omitempty"`
}

type Quote struct {
	Strike     float64  `json:"strike"`
	Expiration string   `json:"expiration"`
	Multiplier int      `json:"multiplier"`
	Bid        *float64 `json:"bid,omitempty"`
	Ask        *float64 `json:"ask,omitempty"`
	Manual     *float64 `json:"manual,omitempty"`
	IV         *float64 `json:"iv,omitempty"`
	Delta      *float64 `json:"delta,omitempty"`
	Vega       *float64 `json:"vega,omitempty"`
	Theta      *float64 `json:"theta,omitempty"`
}

type OptionResult struct {
	Days      *int     `json:"days,omitempty"`
	Spread    *float64 `json:"spread,omitempty"`
	Price     *float64 `json:"price,omitempty"`
	Intrinsic *float64 `json:"intrinsic,omitempty"`
	Extrinsic *float64 `json:"extrinsic,omitempty"`
	Breakeven *float64 `json:"breakeven,omitempty"`
	Required  *float64 `json:"required,omitempty"`
	ExpiryPnL *float64 `json:"expiryPnL,omitempty"`
	Overlap   int      `json:"overlap"`
	Count     int      `json:"count"`
	Warning   string   `json:"warning,omitempty"`
}

func (p OptionInputs) Validate() error {
	if !(p.Spot > 0 && p.Spot <= 1e9) || p.AsOf.IsZero() || !validDate(p.AsOf.In(calendar.NewYork()).Format(time.DateOnly)) {
		return errors.New("请输入同一时刻的有效 SPY 价格和报价时间")
	}
	if p.ExpirySpot != nil && !(*p.ExpirySpot >= 0 && *p.ExpirySpot <= 1e9) {
		return errors.New("到期情景价格须为有效的非负数")
	}
	switch p.Mode {
	case "ask", "mid", "manual":
		return nil
	default:
		return errors.New("请选择有效的报价假设")
	}
}

func AnalyzeOption(p OptionInputs, q Quote, samples []Sample) OptionResult {
	if err := p.Validate(); err != nil {
		return OptionResult{Warning: err.Error()}
	}
	result := OptionResult{}
	for _, sample := range samples {
		for _, outcome := range sample.Outcomes {
			if outcome.Days == 252 {
				result.Count++
				break
			}
		}
	}
	if !(q.Strike > 0 && q.Strike <= 1e9) || q.Multiplier < 1 || q.Multiplier > 100000 || !validDate(q.Expiration) {
		result.Warning = "请核对行权价、到期日和合约乘数"
		return result
	}
	asOf, _ := time.Parse(time.DateOnly, p.AsOf.In(calendar.NewYork()).Format(time.DateOnly))
	expiry, _ := time.Parse(time.DateOnly, q.Expiration)
	days := int(expiry.Sub(asOf) / (24 * time.Hour))
	if days < 0 {
		result.Warning = "到期日早于美东报价日"
		return result
	}

	result.Days = &days

	for _, price := range []*float64{q.Bid, q.Ask, q.Manual} {
		if price != nil && !(*price >= 0 && *price <= 1e9) {
			result.Warning = "请核对每股美元报价"
			return result
		}
	}
	if q.Bid != nil && q.Ask != nil {
		if strictlyAbove(*q.Bid, *q.Ask) {
			result.Warning = "买一高于卖一，请核对报价"
			return result
		}
		result.Spread = number(max(0, *q.Ask-*q.Bid))
	}
	switch p.Mode {
	case "ask":
		result.Price = q.Ask
	case "mid":
		if q.Bid != nil && q.Ask != nil {
			result.Price = number((*q.Bid + *q.Ask) / 2)
		}
	case "manual":
		result.Price = q.Manual
	}
	if result.Price == nil || *result.Price == 0 {
		result.Price = nil
		result.Warning = "所选口径缺少有效报价"
		return result
	}
	price := *result.Price
	result.Intrinsic = number(math.Max(p.Spot-q.Strike, 0))
	result.Extrinsic = number(price - *result.Intrinsic)
	result.Breakeven = number(q.Strike + price)
	result.Required = number(*result.Breakeven/p.Spot - 1)
	if p.ExpirySpot != nil {
		result.ExpiryPnL = number((math.Max(*p.ExpirySpot-q.Strike, 0) - price) * float64(q.Multiplier))
	}
	result.Overlap = CountAbove(samples, *result.Required)
	var warnings []string
	if result.Spread == nil {
		warnings = append(warnings, "买卖盘报价缺失，无法计算价差")
	}
	if strictlyAbove(0, *result.Extrinsic) {
		warnings = append(warnings, "时间价值为负，请核对报价和时间")
	}
	result.Warning = strings.Join(warnings, " · ")
	return result
}
