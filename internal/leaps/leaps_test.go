package leaps

import (
	"math"
	"strings"
	"testing"
	"time"
)

func approx(t *testing.T, value *float64, want float64) {
	t.Helper()
	if value == nil || math.Abs(*value-want) > 1e-12 {
		t.Fatalf("want %g, got %v", want, value)
	}
}

func checkConditions(t *testing.T, conditions []Condition, expected map[string]bool) {
	t.Helper()
	for key, want := range expected {
		found := false
		for _, condition := range conditions {
			if condition.Key == key {
				found = true
				if condition.Met == nil || *condition.Met != want {
					t.Errorf("%s should be %t: %+v", key, want, condition)
				}
			}
		}
		if !found {
			t.Errorf("missing condition %s", key)
		}
	}
}

func TestDocumentSignalAndCallFixture(t *testing.T) {
	day := Indicators{Day: Day{Close: number(600), VIX: number(30)}, High: number(640),
		Trend: number(580), PreviousRSI: number(28), RSI: number(30), FastRSI: number(5)}
	conditions := Evaluate(day, Defaults())
	approx(t, conditions[0].Actual, .0625)
	checkConditions(t, conditions, map[string]bool{"drawdown": true, "above": true, "rsi": false,
		"rsiRecovery": true, "fastRSI": false, "vix": true, "vixHigh": false})
	asOf, _ := time.Parse(time.RFC3339, "2026-12-12T01:00:00Z")
	input := OptionInputs{Spot: 600, AsOf: asOf, Mode: "ask", ExpirySpot: number(648)}
	quote := Quote{Strike: 540, Bid: number(106), Ask: number(108), Manual: number(112), Expiration: "2027-12-11", Multiplier: 100}
	result := AnalyzeOption(input, quote, nil)
	approx(t, result.Intrinsic, 60)
	approx(t, result.Extrinsic, 48)
	approx(t, result.Breakeven, 648)
	approx(t, result.Required, .08)
	approx(t, result.ExpiryPnL, 0)
	approx(t, result.Spread, 2)
	if result.Days == nil || *result.Days != 365 || result.Warning != "" {
		t.Fatalf("unexpected valid quote result: %+v", result)
	}
	input.Mode, input.ExpirySpot = "mid", number(630)
	result = AnalyzeOption(input, quote, nil)
	approx(t, result.Price, 107)
	approx(t, result.ExpiryPnL, -1700)
	input.Mode = "manual"
	result = AnalyzeOption(input, quote, nil)
	approx(t, result.Price, 112)
	quote.Bid, quote.Ask = number(4), number(3)
	if result := AnalyzeOption(input, quote, nil); result.Price != nil || !strings.Contains(result.Warning, "买一高于") {
		t.Fatalf("crossed quote accepted: %+v", result)
	}
	quote.Bid, quote.Ask, input.Mode = nil, nil, "ask"
	if result := AnalyzeOption(input, quote, nil); result.Warning == "" || result.Price != nil {
		t.Fatalf("missing ask accepted: %+v", result)
	}
	quote.Ask = number(2)
	if result := AnalyzeOption(input, quote, nil); result.Warning == "" || *result.Extrinsic != -58 {
		t.Fatalf("negative time value needs warning: %+v", result)
	}
}

func examplePrices(count int) []Indicators {
	days := Align(nil, "2022-01-01", "2026-01-01")[:count]
	for i := range days {
		days[i].Close = number(100)
	}
	return Calculate(days, Defaults())
}

func groupWithKey(groups []Group, key string) Group {
	for _, group := range groups {
		if group.Key == key {
			return group
		}
	}
	panic(key)
}

func TestDocumentBoundariesAndSharedCooldown(t *testing.T) {
	settings := Defaults()
	days := examplePrices(320)
	days[0].Close = number(95)
	days[0].High = number(100)
	days[0].Trend = number(95)
	days[0].RSI, days[0].PreviousRSI = number(30), number(30)
	checkConditions(t, Evaluate(days[0], settings), map[string]bool{"drawdown": true, "above": false, "rsiRecovery": false})
	boundary := Backtest(days, settings, days[0].Date, days[0].Date)
	if len(groupWithKey(boundary, "drawdownBelow").Samples) != 1 {
		t.Fatal("MA equality must be counted in the lower group")
	}
	days[0].Trend = number(94)
	for _, i := range []int{10, 63, 64} {
		days[i].Close, days[i].High, days[i].Trend = number(95), number(100), number(98)
	}
	groups := Backtest(days, settings, days[0].Date, days[64].Date)
	all := groupWithKey(groups, "all").Samples
	main := groupWithKey(groups, "drawdown").Samples
	above := groupWithKey(groups, "drawdownAbove").Samples
	below := groupWithKey(groups, "drawdownBelow").Samples
	if len(all) != 65 || len(main) != 2 || len(above) != 1 || len(below) != 1 ||
		above[0].Date != days[0].Date || below[0].Date != days[64].Date {
		t.Fatalf("incorrect shared cooldown: all=%d main=%v above=%v below=%v", len(all), main, above, below)
	}
	settings.Cooldown = 20
	groups = Backtest(days, settings, days[0].Date, days[64].Date)
	main = groupWithKey(groups, "drawdown").Samples
	if len(main) != 2 || main[1].Date != days[63].Date {
		t.Fatalf("20-session cooldown not used: %v", main)
	}
}

func TestDocumentForwardWindowsAndThresholds(t *testing.T) {
	days := examplePrices(254)
	days[0].Close = number(98)
	days[0].Drawdown = number(.07)
	days[1].Close = number(100)
	days[4].Close = number(95)
	days[64].Close = number(106)
	days[253].Close = number(108)
	group := groupWithKey(Backtest(days, Defaults(), days[0].Date, days[0].Date), "drawdown")
	if len(group.Samples) != 1 {
		t.Fatalf("expected one sample, got %v", group.Samples)
	}
	sample := group.Samples[0]
	if sample.EntryDate != days[1].Date || sample.EntryPrice != 100 || sample.Outcomes[1].Date != days[64].Date {
		t.Fatalf("incorrect focus and entry dates: %+v", sample)
	}
	result := sample.Outcomes[1]
	approx(t, &result.Return, .06)
	approx(t, &result.MAE, -.05)
	approx(t, &result.Lowest, 95)
	approx(t, group.Stats[1].Median, .06)
	if group.Stats[1].Adverse != 1 || group.Stats[1].DeepAdverse != 0 || group.Stats[1].Wins != 1 ||
		group.Stats[2].Coverage[0].Count != 1 || group.Stats[2].Coverage[1].Count != 0 || CountAbove(group.Samples, .08) != 0 {
		t.Fatalf("threshold boundary counted incorrectly: %+v", group.Stats)
	}
	checkConditions(t, Evaluate(days[0], Defaults()), map[string]bool{"drawdown": true})
	for _, incomplete := range [][]Indicators{days[:253], func() []Indicators {
		copyOfDays := append([]Indicators(nil), days...)
		copyOfDays[120].Close = nil
		return copyOfDays
	}()} {
		if samples := groupWithKey(Backtest(incomplete, Defaults(), days[0].Date, days[0].Date), "drawdown").Samples; len(samples) != 0 {
			t.Fatalf("accepted incomplete 252-day future: %v", samples)
		}
	}
}

func TestIndicatorsWarmupGapsAndNoLookahead(t *testing.T) {
	prices := Align(nil, "2022-01-01", "2026-01-01")[:255]
	for i := range prices {
		prices[i].Close = number(100 + float64(i))
	}
	prices[251].Close = number(315)
	prices[252].Close = number(350)
	results := Calculate(prices, Defaults())
	if results[250].High != nil || results[250].Drawdown != nil {
		t.Fatal("251 closes must not warm up the 252-day window")
	}
	approx(t, results[251].High, 350)
	approx(t, results[251].Trend, (152+351)*200.0/2/200-36.0/200)
	approx(t, results[251].Drawdown, .1)
	approx(t, results[251].DailyReturn, -.1)
	if results[251].VIX != nil {
		t.Fatal("missing VIX should stay empty")
	}
	prices[252].Close = number(900)
	prices[253].Close = nil
	recomputed := Calculate(prices, Defaults())
	approx(t, recomputed[251].Drawdown, *results[251].Drawdown)
	approx(t, recomputed[251].RSI, *results[251].RSI)
	if recomputed[254].DailyReturn != nil || recomputed[254].RSI != nil || recomputed[254].Trend != nil {
		t.Fatal("price gap was incorrectly filled or crossed")
	}
}

func TestWilderInitialAverageAndSmoothing(t *testing.T) {
	days := []Day{{Close: number(100)}, {Close: number(102)}, {Close: number(101)}, {Close: number(104)}}
	result := Calculate(days, Defaults())
	if result[1].FastRSI != nil {
		t.Fatal("RSI(2) requires two price changes")
	}
	approx(t, result[2].FastRSI, 100*1.0/1.5)
	approx(t, result[3].FastRSI, 100*2.0/2.25)
	days[1].Close, days[2].Close = number(100), number(100)
	approx(t, Calculate(days, Defaults())[2].FastRSI, 50)
}

func TestReferenceCalendar(t *testing.T) {
	if IsSession("2001-09-11") || IsSession("2025-01-09") || !IsSession("2021-12-31") || !IsSession("2025-11-28") {
		t.Fatal("unexpected session classification")
	}
	days := Align(nil, ReferenceStart, ReferenceEnd)
	for i := range days {
		days[i].Close = number(100)
	}
	settings := Defaults()
	groups := Backtest(Calculate(days, settings), settings, SignalStart, SignalEnd)
	baseline := groups[0].Samples
	if n := len(baseline); n != 6034 || baseline[n-1].Date != "2024-12-26" ||
		baseline[n-1].Outcomes[2].Date != "2025-12-31" {
		t.Fatalf("reference calendar sample count %d, last %+v", n, baseline[n-1])
	}
}

func TestAvailableWindowsIncludeRecentSignalsAndKeepAnnualCoverage(t *testing.T) {
	days := examplePrices(275)
	from, to := days[0].Date, days[len(days)-1].Date
	settings := Defaults()
	group := BacktestAvailable(days, settings, from, to)[0]
	for i, horizon := range []int{20, 63, 252} {
		count := len(days) - horizon - 1
		if stats := group.Stats[i]; stats.Days != horizon || stats.Count != count {
			t.Fatalf("window %d has unexpected sample count: %+v", horizon, stats)
		}
		last := group.Samples[count-1]
		outcome := last.Outcomes[len(last.Outcomes)-1]
		if last.Date != days[count-1].Date || outcome.Days != horizon || outcome.Date != to {
			t.Fatalf("window %d discarded its latest complete sample: %+v", horizon, last)
		}
	}
	asOf, _ := time.Parse(time.RFC3339, "2026-12-12T01:00:00Z")
	input := OptionInputs{Spot: 100, AsOf: asOf, Mode: "ask"}
	quote := Quote{Strike: 100, Ask: number(2), Expiration: "2027-12-11", Multiplier: 100}
	if result := AnalyzeOption(input, quote, group.Samples); result.Count != group.Stats[2].Count {
		t.Fatalf("option coverage denominator counts incomplete annual samples: %+v", result)
	}
}

func TestCompletedSessionUsesNewYorkAndEarlyClose(t *testing.T) {
	for input, want := range map[string]string{
		"2026-12-11T20:59:00Z": "2026-12-10",
		"2026-12-11T21:00:00Z": "2026-12-11",
		"2026-12-12T23:00:00Z": "2026-12-11",
		"2025-11-28T17:59:00Z": "2025-11-26",
		"2025-11-28T18:00:00Z": "2025-11-28",
	} {
		now, _ := time.Parse(time.RFC3339, input)
		if result := CompletedSession(now); result != want {
			t.Errorf("%s: got %s, want %s", input, result, want)
		}
	}
}

func TestCSVAlignmentOfMissingFields(t *testing.T) {
	days, err := ReadCSV(strings.NewReader("\ufeffdate,close,vix\n2025-01-08,580,.\n2025-01-10,,20\n"))
	if err != nil || len(days) != 2 || days[0].VIX != nil || days[1].Close != nil {
		t.Fatalf("wrong reading: %v %v", days, err)
	}
	aligned := Align(map[string]Day{days[0].Date: days[0], days[1].Date: days[1]}, "2025-01-08", "2025-01-13")
	if len(aligned) != 3 || aligned[1].Date != "2025-01-10" || aligned[2].Close != nil {
		t.Fatalf("incorrect missing session: %v", aligned)
	}
	for _, input := range []string{"date,close\n2025-01-09,100\n", "date,vix\n2025-01-08,NaN\n", "date,vix\n2025-01-08,17\n2025-01-08,18\n"} {
		if _, err := ReadCSV(strings.NewReader(input)); err == nil {
			t.Errorf("accepted invalid data: %q", input)
		}
	}
}
