package risk

import (
	"math"
	"testing"

	"huikan/internal/account"
)

func TestBudgetWarning(t *testing.T) {
	p := []account.AdjustedPoint{{NAVPoint: account.NAVPoint{Date: "2025-12-17", NAV: 100}}, {NAVPoint: account.NAVPoint{Date: "2025-12-18", NAV: 80}}}
	for _, flow := range []float64{-20, 20} {
		p[1].NAV = 100 + flow
		p[1].Deposits = max(flow, 0)
		p[1].Withdrawals = max(-flow, 0)
		if w := BudgetDrawdown(p, p[1].Date); w == nil || w.Loss != 0 {
			t.Fatal(w)
		}
	}
	p[1].NAV = 100
	if w := BudgetDrawdown(p, p[1].Date); w == nil || !w.Alert || math.Abs(w.Loss-.2) > 1e-10 {
		t.Fatal(w)
	}
	if BudgetDrawdown(p, "2025-12-19") != nil {
		t.Fatal("stale")
	}
	p[0].Date = "2025-12-16"
	if BudgetDrawdown(p, p[1].Date) != nil {
		t.Fatal("gap")
	}
}
