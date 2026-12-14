package workbench

import (
	"math"
	"testing"

	"huikan/internal/optionpricing"
)

func TestPMCCPriceScenarioAnchorsAtBrokerPnLAndRepricesBothLegs(t *testing.T) {
	const spot, total, shock, rate, yield = 100, -250.0, .10, .04, .01
	longCall := optionpricing.Call{Strike: 90, Years: 365.0 / 365, Rate: rate, DividendYield: yield, American: true}
	shortCall := optionpricing.Call{Strike: 115, Years: 30.0 / 365, Rate: rate, DividendYield: yield, American: true}
	longMark, shortMark := longCall.Price(spot, .30), shortCall.Price(spot, .26)
	baseTotal := float64(total)
	position := pmccScenarioPosition{pmccStatus: pmccStatus{
		Total: &baseTotal, SnapshotDate: "2026-12-11",
		Holdings: []pmccHolding{
			{Side: "long", Quantity: 1, Multiplier: 100, Strike: 90, Days: 365, Mark: &longMark},
			{Side: "long", Quantity: 1, Multiplier: 100, Strike: 90, Days: 365, Mark: &longMark},
			{Side: "short", Quantity: 1, Multiplier: 100, Strike: 115, Days: 30, Mark: &shortMark},
		},
	}}
	points, err := calculatePMCCScenario(spot, spot*shock, rate, yield, true, position)
	if err != nil || len(points) != 21 {
		t.Fatalf("expected 21 scenario points, got %d %v", len(points), err)
	}
	base, up, down := points[10], points[20], points[0]
	if base.Spot != spot || base.Change != 0 || base.Total != total {
		t.Fatalf("0%% must equal broker-derived strategy P/L: %+v", base)
	}
	wantLong := (longCall.Price(up.Spot, .30) - longMark) * 200
	wantShort := -(shortCall.Price(up.Spot, .26) - shortMark) * 100
	if math.Abs(up.LongDelta-wantLong) > .001 || math.Abs(up.ShortDelta-wantShort) > .001 ||
		up.LongDelta <= 0 || up.ShortDelta >= 0 || down.LongDelta >= 0 || down.ShortDelta <= 0 ||
		math.Abs(up.Total-(total+wantLong+wantShort)) > .001 {
		t.Fatalf("wrong long/short attribution or strategy total: up=%+v down=%+v", up, down)
	}
	for _, point := range []pmccScenarioPoint{down, base, up} {
		long := longCall.Valuation(point.Spot, .30)
		short := shortCall.Valuation(point.Spot, .26)
		greeks := point.Greeks
		if math.Abs(greeks.Long.Delta-long.Delta*200) > .001 ||
			math.Abs(greeks.Short.Delta+short.Delta*100) > .001 ||
			math.Abs(greeks.Long.Theta-long.Theta*200) > .001 ||
			math.Abs(greeks.Short.Theta+short.Theta*100) > .001 ||
			math.Abs(greeks.Net.Delta-(long.Delta*200-short.Delta*100)) > .001 ||
			math.Abs(greeks.Net.Theta-(long.Theta*200-short.Theta*100)) > .001 {
			t.Fatalf("greeks did not include quantity, direction and multiplier at %.0f: %+v", point.Spot, greeks)
		}
	}
	const dollars = 17.25
	dollarScenarios, err := calculatePMCCScenario(spot, dollars, rate, yield, true, position)
	if err != nil {
		t.Fatal(err)
	}
	dollarDown, dollarBase, dollarUp := dollarScenarios[0], dollarScenarios[10], dollarScenarios[20]
	if dollarDown.PriceChange != -dollars || dollarDown.Spot != spot-dollars ||
		dollarBase.PriceChange != 0 || dollarBase.Spot != spot || dollarBase.Total != total ||
		dollarUp.PriceChange != dollars || dollarUp.Spot != spot+dollars || dollarUp.Move != dollars/spot {
		t.Fatalf("dollar range did not produce exact endpoints and baseline: down=%+v base=%+v up=%+v", dollarDown, dollarBase, dollarUp)
	}
	if err := pmccScenarioPositionsAvailable(position, "2026-12-14"); err == nil {
		t.Fatal("stale snapshot can not anchor a current scenario")
	}
	position.Holdings[0].Mark = nil
	if _, err := calculatePMCCScenario(spot, spot*shock, rate, yield, true, position); err == nil {
		t.Fatal("accepted a missing option mark")
	}
}
