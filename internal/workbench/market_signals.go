package workbench

import "time"

const (
	marketRSIPeriod = 14
	oversoldRSI     = 30
	panicVIX        = 30
	stressSessions  = 10
)

type marketPriceSignal struct {
	AsOf          string  `json:"asOf"`
	RSI           float64 `json:"rsi"`
	Drawdown20Pct float64 `json:"drawdown20Pct"`
	Close         float64 `json:"close"`
	Average5      float64 `json:"average5"`
	Oversold      bool    `json:"oversold"`
	Stale         bool    `json:"stale"`
}

type marketPanicSignal struct {
	AsOf     string   `json:"asOf"`
	Value    float64  `json:"value"`
	Previous *float64 `json:"previous,omitempty"`
	Elevated bool     `json:"elevated"`
	Stale    bool     `json:"stale"`
}

type marketStabilitySignal struct {
	AboveAverage bool  `json:"aboveAverage"`
	RSIRising    bool  `json:"rsiRising"`
	VIXEasing    *bool `json:"vixEasing,omitempty"`
	Confirmed    *bool `json:"confirmed,omitempty"`
}

type marketSignalReport struct {
	Price        *marketPriceSignal     `json:"price,omitempty"`
	Panic        *marketPanicSignal     `json:"panic,omitempty"`
	Stability    *marketStabilitySignal `json:"stability,omitempty"`
	RecentStress *bool                  `json:"recentStress,omitempty"`
	BottomWatch  *bool                  `json:"bottomWatch,omitempty"`
}

type marketSignalDay struct {
	marketPriceSignal
	Stability    marketStabilitySignal `json:"stability"`
	RecentStress *bool                 `json:"recentStress,omitempty"`
	BottomWatch  *bool                 `json:"bottomWatch,omitempty"`
}

type marketSignalHistory struct {
	SPY      []marketSignalDay   `json:"spy"`
	VIX      []marketPanicSignal `json:"vix"`
	SPYStale bool                `json:"spyStale"`
	VIXStale bool                `json:"vixStale"`
}

func completedMarketDate(now time.Time) time.Time {
	if location, err := time.LoadLocation("America/New_York"); err == nil {
		now = now.In(location)
	}
	date := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	// Allow the daily feeds time to publish closing data before using today's bar.
	if now.Hour() < 17 {
		return date.AddDate(0, 0, -1)
	}
	return date
}

func wilderRSI(candles []spyCandle) []float64 {
	values := make([]float64, len(candles))
	var gain, loss float64
	for i := 1; i < len(candles); i++ {
		change := candles[i].Close - candles[i-1].Close
		up, down := max(change, 0), max(-change, 0)
		if i <= marketRSIPeriod {
			gain += up / marketRSIPeriod
			loss += down / marketRSIPeriod
			if i < marketRSIPeriod {
				continue
			}
		} else {
			gain = (gain*(marketRSIPeriod-1) + up) / marketRSIPeriod
			loss = (loss*(marketRSIPeriod-1) + down) / marketRSIPeriod
		}
		values[i] = 50
		if gain+loss > 0 {
			values[i] = 100 * gain / (gain + loss)
		}
	}
	return values
}

func calculateMarketSignals(candles []spyCandle, candlesStale bool, vix marketReading, completedThrough time.Time) (marketSignalReport, marketSignalHistory) {
	result := marketSignalReport{}
	history := marketSignalHistory{
		SPY: make([]marketSignalDay, 0, len(candles)),
		VIX: make([]marketPanicSignal, 0, len(vix.history)),
	}
	through := completedThrough.Format(time.DateOnly)
	freshFrom := completedThrough.AddDate(0, 0, -4).Format(time.DateOnly)

	vixByDate := make(map[string]float64, len(vix.history))
	for _, reading := range vix.history {
		if reading.AsOf > through {
			break
		}
		vixByDate[reading.AsOf] = reading.Value
		var previous *float64
		if n := len(history.VIX); n > 0 {
			value := history.VIX[n-1].Value
			previous = &value
		}
		history.VIX = append(history.VIX, marketPanicSignal{
			AsOf: reading.AsOf, Value: reading.Value, Previous: previous, Elevated: reading.Value >= panicVIX,
		})
	}
	if n := len(history.VIX); n > 0 {
		last := history.VIX[n-1]
		history.VIXStale = vix.Stale || last.AsOf < freshFrom
		last.Stale = history.VIXStale
		result.Panic = &last
	}

	// The shared price feed is sorted. Keep one completed bar per session.
	daily := make([]spyCandle, 0, len(candles))
	for _, candle := range candles {
		if candle.Date > through {
			break
		}
		if n := len(daily); n > 0 && daily[n-1].Date == candle.Date {
			daily[n-1] = candle
			continue
		}
		daily = append(daily, candle)
	}

	rsi := wilderRSI(daily)
	for i := marketRSIPeriod + stressSessions - 1; i < len(daily); i++ {
		history.SPY = append(history.SPY, marketSignalsAt(daily, rsi, i, vixByDate))
	}
	if n := len(history.SPY); n > 0 {
		last := history.SPY[n-1]
		history.SPYStale = candlesStale || last.AsOf < freshFrom
		last.Stale = history.SPYStale
		result.Price = &last.marketPriceSignal
		if !last.Stale {
			if vix.Stale {
				// The cached closes remain valid for their historical dates, but
				// the current observation waits for VIX to refresh.
				last = marketSignalsAt(daily, rsi, len(daily)-1, nil)
			}
			result.Stability = &last.Stability
			result.RecentStress, result.BottomWatch = last.RecentStress, last.BottomWatch
		}
	}
	return result, history
}

func marketSignalsAt(daily []spyCandle, rsi []float64, index int, vixByDate map[string]float64) marketSignalDay {
	last := daily[index]
	var average5, high20 float64
	for i := index - 19; i <= index; i++ {
		high20 = max(high20, daily[i].Close)
		if i > index-5 {
			average5 += daily[i].Close / 5
		}
	}
	result := marketSignalDay{
		marketPriceSignal: marketPriceSignal{
			AsOf: last.Date, RSI: rsi[index], Drawdown20Pct: (last.Close/high20 - 1) * 100,
			Close: last.Close, Average5: average5, Oversold: rsi[index] < oversoldRSI,
		},
		Stability: marketStabilitySignal{AboveAverage: last.Close > average5, RSIRising: rsi[index] > rsi[index-1]},
	}
	recentStress, stressKnown := false, true
	for i := index - stressSessions + 1; i <= index; i++ {
		value, hasVIX := vixByDate[daily[i].Date]
		stressKnown = stressKnown && hasVIX
		if rsi[i] < oversoldRSI || (hasVIX && value >= panicVIX) {
			recentStress = true
		}
	}
	if recentStress || stressKnown {
		result.RecentStress = &recentStress
	}
	vixLast, hasLast := vixByDate[last.Date]
	vixPrior, hasPrior := vixByDate[daily[index-1].Date]
	if !hasLast || !hasPrior {
		return result
	}
	easing := vixLast < vixPrior
	confirmed := result.Stability.AboveAverage && result.Stability.RSIRising && easing
	result.Stability.VIXEasing = &easing
	result.Stability.Confirmed = &confirmed
	if !confirmed || result.RecentStress != nil {
		watch := confirmed && recentStress
		result.BottomWatch = &watch
	}
	return result
}
