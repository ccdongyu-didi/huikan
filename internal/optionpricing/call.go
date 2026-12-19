package optionpricing

import (
	"errors"
	"math"
)

const (
	treeSteps        = 128
	maxVolatility    = 5
	markToleranceUSD = .005
)

type Option struct {
	Put                 bool
	Strike, Years       float64
	Rate, DividendYield float64
	American            bool
}

// Call retains the existing call-only construction API.
type Call struct {
	Strike, Years       float64
	Rate, DividendYield float64
	American            bool
}

func (c Call) option() Option {
	return Option{Strike: c.Strike, Years: c.Years, Rate: c.Rate, DividendYield: c.DividendYield, American: c.American}
}

func (c Call) Price(spot, vol float64) float64           { return c.option().Price(spot, vol) }
func (c Call) Valuation(spot, vol float64) CallValuation { return c.option().Valuation(spot, vol) }
func (c Call) ImpliedVolatility(spot, mark float64) (float64, error) {
	return c.option().ImpliedVolatility(spot, mark)
}

func (c Option) Price(spot, volatility float64) float64 {
	price, _ := c.priceAndDelta(spot, volatility)
	return price
}

func (c Option) priceAndDelta(spot, volatility float64) (float64, float64) {
	direction := 1.0
	if c.Put {
		direction = -1
	}
	if c.Years <= 0 {
		return max(direction*(spot-c.Strike), 0), 0
	}
	dt := c.Years / treeSteps
	spread := volatility * math.Sqrt(dt)
	// Center an equal-probability tree so its expected stock growth at
	// each step is exactly the risk-neutral growth net of dividend yield.
	center := (c.Rate-c.DividendYield)*dt - math.Log(math.Cosh(spread))
	discount := math.Exp(-c.Rate * dt)
	sibling := math.Exp(2 * spread)
	down := math.Exp(spread - center)

	var prices [treeSteps + 1]float64
	first := spot * math.Exp((center-spread)*treeSteps)
	stock := first
	for node := range prices {
		prices[node] = max(direction*(stock-c.Strike), 0)
		stock *= sibling
	}
	for step := treeSteps - 1; step > 0; step-- {
		first *= down
		stock = first
		for node := 0; node <= step; node++ {
			hold := discount * (prices[node] + prices[node+1]) / 2
			if c.American {
				hold = max(hold, direction*(stock-c.Strike))
			}
			prices[node] = hold
			stock *= sibling
		}
	}
	hold := discount * (prices[0] + prices[1]) / 2
	immediate := direction * (spot - c.Strike)
	if c.American && immediate > hold {
		return immediate, direction
	}
	// Use the first-step replicating slope. Differencing root prices around
	// an individual terminal node makes the estimated delta jump between nodes.
	gap := spot * math.Exp(center-spread) * math.Expm1(2*spread)
	if gap > spot*1e-9 {
		return hold, (prices[1] - prices[0]) / gap
	}
	return hold, 0
}

type CallValuation struct {
	Price float64
	Delta float64
	Theta float64
}

// Valuation holds volatility, rates and dividends fixed. Theta is the price
// difference after one calendar day, using the expiry payoff when necessary.
func (c Option) Valuation(spot, volatility float64) CallValuation {
	price, delta := c.priceAndDelta(spot, volatility)
	if spot > 0 && (c.Years <= 0 || volatility <= 1e-7) {
		// At expiration or zero volatility the up and down nodes coincide.
		bump := spot * .001
		delta = (c.Price(spot+bump, volatility) - c.Price(spot-bump, volatility)) / (2 * bump)
	}
	nextDay := c
	nextDay.Years = max(0, c.Years-1.0/365)
	return CallValuation{Price: price, Delta: delta, Theta: nextDay.Price(spot, volatility) - price}
}

func (c Option) ImpliedVolatility(spot, mark float64) (float64, error) {
	if c.Years <= 0 || spot <= 0 || c.Strike <= 0 || mark < 0 ||
		math.IsNaN(spot) || math.IsNaN(mark) || math.IsInf(spot, 0) || math.IsInf(mark, 0) {
		return 0, errors.New("标的价、期权报价或到期日无效")
	}
	low, high := 0.0, float64(maxVolatility)
	minimum := c.Price(spot, low)
	if mark < minimum-markToleranceUSD || mark > c.Price(spot, high)+markToleranceUSD {
		return 0, errors.New("日终报价超出定价范围，请核对同日标的价、合约报价及利率和股息假设")
	}
	if mark <= minimum+markToleranceUSD {
		return 0, nil
	}
	for range 32 {
		mid := (low + high) / 2
		if c.Price(spot, mid) < mark {
			low = mid
		} else {
			high = mid
		}
	}
	return (low + high) / 2, nil
}
