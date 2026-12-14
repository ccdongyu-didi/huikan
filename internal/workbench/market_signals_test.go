package workbench

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestMarketSignalsNeedStressAndAlignedStabilization(t *testing.T) {
	end := time.Date(2026, time.December, 11, 0, 0, 0, 0, time.UTC)
	daily := make([]spyCandle, 31)
	vix := marketReading{}
	for i := range daily {
		date := end.AddDate(0, 0, i-len(daily)+1).Format(time.DateOnly)
		daily[i] = spyCandle{Date: date, Close: 130 - float64(i)}
		vix.history = append(vix.history, marketReading{AsOf: date, Value: 29})
	}
	vix.history[len(daily)-2].Value = 30

	decline, _ := calculateMarketSignals(daily, false, vix, end)
	if decline.Price == nil || decline.Price.RSI != 0 || !decline.Price.Oversold || decline.BottomWatch == nil || *decline.BottomWatch {
		t.Fatalf("decline should meet oversold, but not bottom-watch conditions: %+v", decline)
	}
	last := len(daily) - 1
	daily[last].Close = 111
	tomorrow := end.AddDate(0, 0, 1).Format(time.DateOnly)
	daily = append(daily, spyCandle{Date: tomorrow, Close: 1})
	confirmed, history := calculateMarketSignals(daily, false, vix, end)
	if confirmed.Price == nil || confirmed.Price.AsOf != end.Format(time.DateOnly) ||
		confirmed.Stability == nil || confirmed.Stability.Confirmed == nil || !*confirmed.Stability.Confirmed ||
		confirmed.BottomWatch == nil || !*confirmed.BottomWatch {
		t.Fatalf("confirmed recovery should use the latest completed day: %+v", confirmed)
	}
	if want := (111.0/119.0 - 1) * 100; math.Abs(confirmed.Price.Drawdown20Pct-want) > 1e-9 {
		t.Fatalf("unexpected drawdown: got %v want %v", confirmed.Price.Drawdown20Pct, want)
	}

	if len(history.SPY) != 8 || len(history.VIX) != 31 {
		t.Fatalf("unexpected history size: %d SPY, %d VIX", len(history.SPY), len(history.VIX))
	}
	prior := history.SPY[len(history.SPY)-2]
	historical, _ := calculateMarketSignals(daily[:last], false, vix, end.AddDate(0, 0, -1))
	if historical.Price == nil || prior.AsOf != historical.Price.AsOf || prior.RSI != historical.Price.RSI ||
		prior.BottomWatch == nil || *prior.BottomWatch || historical.BottomWatch == nil || *historical.BottomWatch {
		t.Fatalf("historical point differs from its as-of snapshot: %+v, %+v", prior, historical)
	}

	vix.history = vix.history[:last]
	unaligned, _ := calculateMarketSignals(daily, false, vix, end)
	if unaligned.Stability == nil || unaligned.Stability.VIXEasing != nil || unaligned.BottomWatch != nil {
		t.Fatalf("a mismatched VIX date must not confirm the signal: %+v", unaligned)
	}
	stale, _ := calculateMarketSignals(daily, true, vix, end)
	if stale.Price == nil || !stale.Price.Stale || stale.Stability != nil || stale.BottomWatch != nil {
		t.Fatalf("cached candles should display as a historical reading: %+v", stale)
	}
}

func TestReadVIXKeepsHistoricalClosingDates(t *testing.T) {
	csv := "DATE,OPEN,HIGH,LOW,CLOSE\n12/11/2026,29,34,29,30\n12/09/2026,23,23,21,22\n12/10/2026,32,34,30,32\n"
	value, err := readVIX(strings.NewReader(csv))
	if err != nil || value.AsOf != "2026-12-11" || len(value.history) != 3 || value.Previous == nil || *value.Previous != 32 {
		t.Fatalf("unexpected VIX reading: %+v, %v", value, err)
	}
	report, _ := calculateMarketSignals(nil, false, value, time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC))
	if report.Panic == nil || !report.Panic.Elevated || report.Price != nil || report.BottomWatch != nil {
		t.Fatalf("VIX at threshold should work independently: %+v", report)
	}
}
