package risk

import (
	"context"
	"math"
	"testing"

	"huikan/internal/optionpricing"
	"huikan/internal/positions"
)

func TestStressSpreadPartialCoverage(t *testing.T) {
	long := optionpricing.Call{Strike: 90, Years: 1, Rate: ScenarioRate, DividendYield: ScenarioYield, American: true}
	short := optionpricing.Call{Strike: 115, Years: 30. / 365, Rate: ScenarioRate, DividendYield: ScenarioYield, American: true}
	longMark, shortMark := long.Price(100, .3), short.Price(100, .26)
	contract := func(strike, qty float64, expiry string, mark *float64) Contract {
		return Contract{Position: positions.Position{PositionDetails: positions.PositionDetails{Symbol: "SPY"}, Quantity: qty, Multiplier: 100, Mark: mark}, Right: "C", Expiry: expiry, Strike: strike}
	}
	report := Stress{Date: "2026-12-11", Spot: 100, Book: Book{Contracts: []Contract{
		contract(90, 1, "2027-12-11", &longMark),
		contract(115, -1, "2027-01-10", &shortMark),
		contract(110, 1, "2027-01-10", nil),
	}}}
	if err := report.Calculate(context.Background(), 5, Grid{}); err != nil {
		t.Fatal(err)
	}
	expected := 100 * (long.Price(95, .3) - longMark - short.Price(95, .26) + shortMark)
	if report.Covered != 2 || report.Contracts[2].Reason == "" || len(report.Points) == 0 || report.Points[0].Spot != 95 || math.Abs(report.Points[0].Change-expected) > .001 {
		t.Fatalf("expected %.4f with two priced contracts, got %+v", expected, report)
	}
	missing := Stress{Date: report.Date, Spot: 100, Book: Book{Contracts: []Contract{contract(110, 1, "2027-01-10", nil)}}}
	if err := missing.Calculate(context.Background(), 5, Grid{}); err != nil || missing.Covered != 0 || len(missing.Points) != 0 || missing.Message == "" {
		t.Fatalf("missing marks: %+v, %v", missing, err)
	}
}
