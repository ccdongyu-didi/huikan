package workbench

import "testing"

func TestPMCCResidualValues(t *testing.T) {
	price, spot := 12., 610.
	holding := pmccHolding{Mark: &price, Strike: 600, Multiplier: 100, Quantity: 2}
	value := pmccResidualValues(holding, &spot)
	if value.Total == nil || *value.Total != 1200 || value.Intrinsic == nil || *value.Intrinsic != 1000 ||
		value.TimeValue == nil || *value.TimeValue != 200 {
		t.Fatalf("wrong per-contract values: %+v", value)
	}
	price, spot = 0, 590
	value = pmccResidualValues(holding, &spot)
	if value.Total == nil || *value.Total != 0 || value.Intrinsic == nil || *value.Intrinsic != 0 || value.TimeValue == nil || *value.TimeValue != 0 {
		t.Fatalf("zero is a valid verified residual: %+v", value)
	}
	price, spot = 5, 610
	value = pmccResidualValues(holding, &spot)
	if value.Total == nil || *value.Total != 500 || value.Intrinsic != nil || value.TimeValue != nil || value.Reason == "" {
		t.Fatalf("inconsistent decomposition: %+v", value)
	}
	holding.Mark, holding.Status = nil, "持仓张数不一致"
	value = pmccResidualValues(holding, &spot)
	if value.Total != nil || value.Reason != holding.Status {
		t.Fatalf("unreconciled position should omit its total: %+v", value)
	}
}
