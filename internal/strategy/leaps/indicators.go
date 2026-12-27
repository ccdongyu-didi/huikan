package leaps

type Indicators struct {
	Day
	High        *float64 `json:"high,omitempty"`
	Drawdown    *float64 `json:"drawdown,omitempty"`
	Trend       *float64 `json:"trend,omitempty"`
	RSI         *float64 `json:"rsi,omitempty"`
	PreviousRSI *float64 `json:"previousRSI,omitempty"`
	FastRSI     *float64 `json:"fastRSI,omitempty"`
	DailyReturn *float64 `json:"dailyReturn,omitempty"`
	Bias        *float64 `json:"bias,omitempty"`
}

type wilder struct {
	count, period int
	gain, loss    float64
}

func (r *wilder) step(change float64) *float64 {
	up, down := max(change, 0), max(-change, 0)
	r.count++
	if r.count <= r.period {
		r.gain += up / float64(r.period)
		r.loss += down / float64(r.period)
	} else {
		r.gain = (r.gain*float64(r.period-1) + up) / float64(r.period)
		r.loss = (r.loss*float64(r.period-1) + down) / float64(r.period)
	}
	if r.count < r.period {
		return nil
	}
	if r.gain+r.loss == 0 {
		return number(50)
	}
	return number(100 * r.gain / (r.gain + r.loss))
}

func Calculate(days []Day, settings Settings) []Indicators {
	result := make([]Indicators, len(days))
	slow, fast := wilder{period: settings.RSIWindow}, wilder{period: settings.FastRSIWindow}
	start := 0
	mean := func(end, window int) *float64 {
		if end-start+1 < window {
			return nil
		}
		var sum float64
		for i := end - window + 1; i <= end; i++ {
			sum += *days[i].Close
		}
		return number(sum / float64(window))
	}
	for i, day := range days {
		item := Indicators{Day: day}
		if day.Close == nil {
			start = i + 1
			slow, fast = wilder{period: settings.RSIWindow}, wilder{period: settings.FastRSIWindow}
			result[i] = item
			continue
		}
		close := *day.Close
		if i-start+1 >= settings.HighWindow {
			high := close
			for j := i - settings.HighWindow + 1; j < i; j++ {
				high = max(high, *days[j].Close)
			}
			item.High, item.Drawdown = number(high), number(1-close/high)
		}
		item.Trend = mean(i, settings.TrendWindow)
		if average := mean(i, settings.BiasWindow); average != nil {
			item.Bias = number(close / *average - 1)
		}
		if i > start {
			previous := *days[i-1].Close
			item.DailyReturn = number(close/previous - 1)
			item.PreviousRSI = result[i-1].RSI
			item.RSI, item.FastRSI = slow.step(close-previous), fast.step(close-previous)
		}
		result[i] = item
	}
	return result
}
