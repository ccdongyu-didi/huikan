package leaps

import (
	"errors"
	"math"
)

type Settings struct {
	HighWindow       int       `json:"highWindow"`
	TrendWindow      int       `json:"trendWindow"`
	RSIWindow        int       `json:"rsiWindow"`
	FastRSIWindow    int       `json:"fastRSIWindow"`
	BiasWindow       int       `json:"biasWindow"`
	Cooldown         int       `json:"cooldown"`
	Drawdown         float64   `json:"drawdown"`
	DeepDrawdown     float64   `json:"deepDrawdown"`
	RSIThreshold     float64   `json:"rsiThreshold"`
	FastRSIThreshold float64   `json:"fastRSIThreshold"`
	VIXThreshold     float64   `json:"vixThreshold"`
	HighVIXThreshold float64   `json:"highVIXThreshold"`
	DailyDecline     float64   `json:"dailyDecline"`
	DeepDailyDecline float64   `json:"deepDailyDecline"`
	BiasDecline      float64   `json:"biasDecline"`
	Adverse          float64   `json:"adverse"`
	DeepAdverse      float64   `json:"deepAdverse"`
	Coverage         []float64 `json:"coverage"`
}

func Defaults() Settings {
	return Settings{
		HighWindow: 252, TrendWindow: 200, RSIWindow: 14, FastRSIWindow: 2, BiasWindow: 20, Cooldown: 63,
		Drawdown: .05, DeepDrawdown: .10, RSIThreshold: 30, FastRSIThreshold: 5, VIXThreshold: 30, HighVIXThreshold: 40,
		DailyDecline: .01, DeepDailyDecline: .02, BiasDecline: .05, Adverse: .05, DeepAdverse: .10,
		Coverage: []float64{.05, .08, .10},
	}
}

func (s Settings) Validate() error {
	for _, value := range []int{s.HighWindow, s.TrendWindow, s.RSIWindow, s.FastRSIWindow, s.BiasWindow} {
		if value < 1 || value > 1500 {
			return errors.New("指标窗口须为 1–1500 个交易日")
		}
	}
	if s.Cooldown < 0 || s.Cooldown > 1500 {
		return errors.New("去重间隔须为 0–1500 个交易日")
	}
	for _, value := range []float64{s.Drawdown, s.DeepDrawdown, s.DailyDecline, s.DeepDailyDecline, s.BiasDecline, s.Adverse, s.DeepAdverse} {
		if !(value > 0 && value < 1) {
			return errors.New("回撤、跌幅和不利变动阈值须在 0% 和 100% 之间")
		}
	}
	if !(s.RSIThreshold > 0 && s.RSIThreshold <= 100 && s.FastRSIThreshold > 0 && s.FastRSIThreshold <= 100 &&
		s.VIXThreshold > 0 && s.HighVIXThreshold >= s.VIXThreshold && s.HighVIXThreshold <= 1000) {
		return errors.New("RSI 或 VIX 阈值无效")
	}
	if s.DeepDrawdown < s.Drawdown || s.DeepDailyDecline < s.DailyDecline || s.DeepAdverse < s.Adverse {
		return errors.New("深回撤、深跌幅和较高不利变动阈值应大于或等于对应主阈值")
	}
	if len(s.Coverage) != 3 {
		return errors.New("请输入三档历史涨幅门槛")
	}
	for i, value := range s.Coverage {
		if math.IsNaN(value) || value <= -1 || value > 10 || (i > 0 && value <= s.Coverage[i-1]) {
			return errors.New("历史涨幅门槛须依次递增")
		}
	}
	return nil
}

type Condition struct {
	Key       string   `json:"key"`
	Label     string   `json:"label"`
	Actual    *float64 `json:"actual,omitempty"`
	Previous  *float64 `json:"previous,omitempty"`
	Threshold *float64 `json:"threshold,omitempty"`
	Operator  string   `json:"operator"`
	Met       *bool    `json:"met,omitempty"`
}

func Evaluate(d Indicators, s Settings) []Condition {
	evaluate := func(key, label, operator string, actual, threshold *float64) Condition {
		condition := Condition{Key: key, Label: label, Operator: operator, Actual: actual, Threshold: threshold}
		if actual == nil || threshold == nil {
			return condition
		}
		var meets bool
		switch operator {
		case "≥":
			meets = atLeast(*actual, *threshold)
		case "≤":
			meets = atMost(*actual, *threshold)
		case ">":
			meets = strictlyAbove(*actual, *threshold)
		case "<":
			meets = strictlyAbove(*threshold, *actual)
		}
		condition.Met = &meets
		return condition
	}
	drawdown := d.Drawdown
	if drawdown == nil && d.High != nil && d.Close != nil {
		drawdown = number(1 - *d.Close / *d.High)
	}
	recovery := Condition{Key: "rsiRecovery", Label: "RSI 回升", Operator: "上穿", Actual: d.RSI, Previous: d.PreviousRSI, Threshold: number(s.RSIThreshold)}
	if d.RSI != nil && d.PreviousRSI != nil {
		meets := strictlyAbove(s.RSIThreshold, *d.PreviousRSI) && atLeast(*d.RSI, s.RSIThreshold)
		recovery.Met = &meets
	}
	return []Condition{
		evaluate("drawdown", "滚动高点回撤", "≥", drawdown, number(s.Drawdown)),
		evaluate("above", "高于长期均线", ">", d.Close, d.Trend),
		evaluate("drawdownDeep", "深回撤", "≥", drawdown, number(s.DeepDrawdown)),
		evaluate("rsi", "RSI 超卖", "<", d.RSI, number(s.RSIThreshold)),
		recovery,
		evaluate("fastRSI", "短期 RSI 超卖", "<", d.FastRSI, number(s.FastRSIThreshold)),
		evaluate("vix", "VIX 高波动", "≥", d.VIX, number(s.VIXThreshold)),
		evaluate("vixHigh", "VIX 极高波动", "≥", d.VIX, number(s.HighVIXThreshold)),
		evaluate("decline", "单日下跌", "≤", d.DailyReturn, number(-s.DailyDecline)),
		evaluate("declineDeep", "单日深跌", "≤", d.DailyReturn, number(-s.DeepDailyDecline)),
		evaluate("bias", "均线负乖离", "≤", d.Bias, number(-s.BiasDecline)),
	}
}
