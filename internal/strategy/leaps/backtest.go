package leaps

import "sort"

const (
	ReferenceStart = "2000-01-03"
	ReferenceEnd   = "2025-12-31"
	SignalStart    = "2001-01-01"
	SignalEnd      = "2024-12-31"
)

var horizons = [...]int{20, 63, 252}

type Outcome struct {
	Days   int     `json:"days"`
	Date   string  `json:"date"`
	Return float64 `json:"return"`
	MAE    float64 `json:"mae"`
	Lowest float64 `json:"lowest"`
}

type Sample struct {
	Date       string    `json:"date"`
	EntryDate  string    `json:"entryDate"`
	EntryPrice float64   `json:"entryPrice"`
	Outcomes   []Outcome `json:"outcomes"`
}

type ThresholdCount struct {
	Threshold float64 `json:"threshold"`
	Count     int     `json:"count"`
}

type Statistics struct {
	Days        int              `json:"days"`
	Count       int              `json:"count"`
	Wins        int              `json:"wins"`
	Mean        *float64         `json:"mean,omitempty"`
	Median      *float64         `json:"median,omitempty"`
	Adverse     int              `json:"adverse"`
	DeepAdverse int              `json:"deepAdverse"`
	Coverage    []ThresholdCount `json:"coverage,omitempty"`
}

type Group struct {
	Key     string       `json:"key"`
	Label   string       `json:"label"`
	Samples []Sample     `json:"samples"`
	Stats   []Statistics `json:"stats"`
}

func Backtest(days []Indicators, settings Settings, from, to string) []Group {
	return backtest(days, settings, from, to, horizons[:])
}

// BacktestAvailable evaluates each window with its own complete samples and cooldown.
func BacktestAvailable(days []Indicators, settings Settings, from, to string) []Group {
	groups := backtest(days, settings, from, to, horizons[:1])
	for i := 1; i < len(horizons); i++ {
		window := backtest(days, settings, from, to, horizons[i:i+1])
		for j := range groups {
			group := &groups[j]
			group.Stats = append(group.Stats, window[j].Stats...)
			byDate := make(map[string]int, len(group.Samples))
			for k, sample := range group.Samples {
				byDate[sample.Date] = k
			}
			for _, sample := range window[j].Samples {
				if k, exists := byDate[sample.Date]; exists {
					group.Samples[k].Outcomes = append(group.Samples[k].Outcomes, sample.Outcomes...)
				} else {
					group.Samples = append(group.Samples, sample)
				}
			}
			sort.Slice(group.Samples, func(a, b int) bool { return group.Samples[a].Date < group.Samples[b].Date })
		}
	}
	return groups
}

func backtest(days []Indicators, settings Settings, from, to string, windows []int) []Group {
	drawdownLabel := "主回撤"
	groups := []Group{
		{Key: "all", Label: "全部合格交易日"},
		{Key: "drawdownAbove", Label: drawdownLabel + " · 高于长期均线"},
		{Key: "drawdownBelow", Label: drawdownLabel + " · 低于或等于长期均线"},
	}
	for _, condition := range Evaluate(Indicators{}, settings) {
		if condition.Key != "above" {
			groups = append(groups, Group{Key: condition.Key, Label: condition.Label})
		}
	}
	byKey := make(map[string]*Group, len(groups))
	for i := range groups {
		byKey[groups[i].Key] = &groups[i]
		groups[i].Samples = []Sample{}
	}
	next := make(map[string]int)
	lastHorizon := windows[len(windows)-1]
	missing := make([]int, len(days)+1)
	for i, day := range days {
		missing[i+1] = missing[i]
		if day.Close == nil {
			missing[i+1]++
		}
	}
	for t, day := range days {
		j := t + 1
		end := j + lastHorizon
		if day.Date < from || day.Date > to || end >= len(days) || missing[end+1] != missing[t] {
			continue
		}
		entry := *days[j].Close
		sample := Sample{Date: day.Date, EntryDate: days[j].Date, EntryPrice: entry}
		lowest := *days[j+1].Close
		previous := 0
		for _, horizon := range windows {
			for i := j + previous + 1; i <= j+horizon; i++ {
				lowest = min(lowest, *days[i].Close)
			}
			close := days[j+horizon]
			sample.Outcomes = append(sample.Outcomes, Outcome{
				Days: horizon, Date: close.Date, Return: *close.Close/entry - 1,
				MAE: min(0, lowest/entry-1), Lowest: lowest,
			})
			previous = horizon
		}
		byKey["all"].Samples = append(byKey["all"].Samples, sample)
		for _, condition := range Evaluate(day, settings) {
			key := condition.Key
			group := byKey[key]
			if group == nil || condition.Met == nil || !*condition.Met || t < next[key] {
				continue
			}
			group.Samples = append(group.Samples, sample)
			next[key] = t + settings.Cooldown + 1
			// Trend groups share the main drawdown event dates and cooldown.
			if key == "drawdown" && day.Trend != nil {
				group = byKey["drawdownBelow"]
				if strictlyAbove(*day.Close, *day.Trend) {
					group = byKey["drawdownAbove"]
				}
				group.Samples = append(group.Samples, sample)
			}
		}
	}
	for i := range groups {
		groups[i].Stats = summarize(groups[i].Samples, settings, windows)
	}
	return groups
}

func summarize(samples []Sample, settings Settings, windows []int) []Statistics {
	stats := make([]Statistics, 0, len(windows))
	for i, horizon := range windows {
		row := Statistics{Days: horizon, Count: len(samples)}
		if horizon == 252 {
			for _, threshold := range settings.Coverage {
				row.Coverage = append(row.Coverage, ThresholdCount{Threshold: threshold, Count: CountAbove(samples, threshold)})
			}
		}
		if len(samples) > 0 {
			values := make([]float64, 0, len(samples))
			var sum float64
			for _, sample := range samples {
				outcome := sample.Outcomes[i]
				values = append(values, outcome.Return)
				sum += outcome.Return
				if strictlyAbove(outcome.Return, 0) {
					row.Wins++
				}
				if atMost(outcome.MAE, -settings.Adverse) {
					row.Adverse++
				}
				if atMost(outcome.MAE, -settings.DeepAdverse) {
					row.DeepAdverse++
				}
			}
			sort.Float64s(values)
			n := len(values)
			row.Mean = number(sum / float64(n))
			row.Median = number((values[(n-1)/2] + values[n/2]) / 2)
		}
		stats = append(stats, row)
	}
	return stats
}

func CountAbove(samples []Sample, threshold float64) int {
	count := 0
	for _, sample := range samples {
		for _, outcome := range sample.Outcomes {
			if outcome.Days == 252 && strictlyAbove(outcome.Return, threshold) {
				count++
				break
			}
		}
	}
	return count
}
