package workbench

import (
	"math"
	"reflect"
	"testing"

	"huikan/internal/optionpricing"
)

func TestRiskAlertsPrioritizeUncoveredAndKeepConcurrentReasons(t *testing.T) {
	const day = "2026-12-11"
	spot := 105.0
	strategy := riskStrategy{pmccStrategy: pmccStrategy{ID: 7, Name: "SPY PMCC"}, Asset: "SPY",
		pmccStatus: pmccStatus{Holdings: []pmccHolding{
			{ID: "long", Side: "long", Expiration: "2026-12-16", Strike: 90, Quantity: 1, Days: 5},
			{ID: "short", Side: "short", Expiration: "2026-12-18", Strike: 100, Quantity: 2, Covered: 1, Days: 7, Multiplier: 100},
		}},
	}
	alerts := riskAlerts([]riskStrategy{strategy}, day, "2026-12-17", &spot)
	if len(alerts) != 2 || alerts[0].HoldingID != "short" || alerts[0].StrategyID != 7 ||
		!reflect.DeepEqual(alerts[0].Reasons, []string{"1 张未覆盖", "距到期 7 个自然日", "实值 · SPY 收盘 $105.00", "持仓跨手填 SPY 除息日 2026-12-17"}) {
		t.Fatalf("unexpected alerts: %+v", alerts)
	}
}

func TestRiskStressMatchesPMCCModelAndReportsPartialCoverage(t *testing.T) {
	const day = "2026-12-11"
	spot, total := 100., 250.
	long := optionpricing.Call{Strike: 90, Years: 1, Rate: riskScenarioRate, DividendYield: riskScenarioYield, American: true}
	short := optionpricing.Call{Strike: 115, Years: 30. / 365, Rate: riskScenarioRate, DividendYield: riskScenarioYield, American: true}
	longMark, shortMark := long.Price(spot, .3), short.Price(spot, .26)
	strategies := []riskStrategy{
		{pmccStrategy: pmccStrategy{ID: 1, Name: "SPY"}, Asset: "SPY", pmccStatus: pmccStatus{
			SnapshotDate: day, Total: &total, Holdings: []pmccHolding{
				{ID: "long1", Side: "long", Days: 365, Strike: 90, Multiplier: 100, Quantity: 1, Mark: &longMark},
				{ID: "short1", Side: "short", Days: 30, Strike: 115, Multiplier: 100, Quantity: 1, Mark: &shortMark},
			},
		}},
		{pmccStrategy: pmccStrategy{ID: 2, Name: "QQQ"}, Asset: "QQQ",
			pmccStatus: pmccStatus{SnapshotDate: day, Holdings: []pmccHolding{{ID: "qqq", Side: "long"}}}},
		{pmccStrategy: pmccStrategy{ID: 3, Name: "未核对"}, Asset: "SPY",
			pmccStatus: pmccStatus{SnapshotDate: "2026-12-10", Total: &total, Holdings: []pmccHolding{{ID: "long2", Side: "long"}}}},
	}
	legs := map[string]pmccLeg{"long1": {contract: "L"}, "short1": {contract: "S"}}
	snapshot := pmccPositionDay{Date: day, Positions: map[string]pmccPosition{"L": {Quantity: 2}, "S": {Quantity: -1}, "QQQ": {Quantity: 1}}}
	stress := buildRiskStress(strategies, legs, snapshot, day, "测试", &spot)
	expected := 100 * (long.Price(95, .3) - longMark - short.Price(95, .26) + shortMark)
	if stress.Change == nil || math.Abs(*stress.Change-expected) > .001 || stress.Covered != 1 || *stress.Contracts != 3 ||
		len(stress.Rows) != 3 || stress.Rows[1].Change != nil || stress.Rows[1].Reason == "" || stress.Rows[2].Reason == "" {
		t.Fatalf("unexpected stress scope or result: %+v", stress)
	}
	if result := buildRiskStress(strategies, legs, snapshot, day, "", nil); result.Change != nil || result.Covered != 0 {
		t.Fatalf("missing price must not produce a stress value: %+v", result)
	}
}
