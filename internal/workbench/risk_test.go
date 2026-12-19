package workbench

import (
	"encoding/json"
	"math"
	"reflect"
	"testing"

	"huikan/internal/optionpricing"
)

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

func TestRiskDataGapsDistinguishFundingHoldings(t *testing.T) {
	const target = "2026-12-11"
	const previous = "2026-12-10"
	account := riskAccount{ID: "A", NAVDate: target, Currency: "EUR"}
	adjusted := []ibkrAdjustedPoint{{ibkrNAVPoint: ibkrNAVPoint{Date: previous}}}
	want := []riskDataGap{
		{Kind: "cash", Target: target, Through: previous},
		{Kind: "positions", Target: target, Through: previous},
	}
	if got := riskDataGaps(account, target, previous, adjusted); !reflect.DeepEqual(got, want) {
		t.Fatalf("risk gaps did not distinguish funding from positions: %+v", got)
	}
}

func TestRiskPageSummary(t *testing.T) {
	s, day := stressFixture(t)
	// The dashboard must not parse strategy executions or reject obsolete form parameters.
	if _, err := s.db.Exec("INSERT INTO ibkr_trade_executions VALUES ('test','A','123',?,'invalid')", day.Date); err != nil {
		t.Fatal(err)
	}
	w := serveAPI(t, s, "GET", "/api/risk?account=A&currency=USD&exDate=invalid", "")
	var fields map[string]json.RawMessage
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &fields) != nil || fields["account"] == nil || fields["snapshotDate"] == nil {
		t.Fatal(w.Body.String())
	}
	for _, key := range []string{"alerts", "stress", "exDate"} {
		if fields[key] != nil {
			t.Fatal(key)
		}
	}
}

func TestRiskKeepsUnreportedStrategyAccount(t *testing.T) {
	s, day := stressFixture(t)
	stressFill(t, s, "B", day.Date, "2", "123", "C", "100")
	stressFill(t, s, "C", day.Date, "3", "124", "C", "100")
	if _, err := s.db.Exec("INSERT INTO pmcc_strategy_legs VALUES (?,1)", ibkrCloseKey("B", "123")); err != nil {
		t.Fatal(err)
	}
	w := serveAPI(t, s, "GET", "/api/risk?account=B&currency=USD", "")
	var got riskReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Account == nil || got.Account.ID != "B" || len(got.Accounts) != 2 || len(got.DataGaps) != 2 {
		t.Fatal(w.Body.String())
	}
}
