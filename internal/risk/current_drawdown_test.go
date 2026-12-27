package risk

import (
	"testing"

	"huikan/internal/account"
)

func TestCurrentDrawdown(t *testing.T) {
	if CurrentDrawdown(nil) != nil {
		t.Fatal("missing history must not imply zero drawdown")
	}
	points := []account.AdjustedPoint{{Baseline: "a", Profit: 50}, {Baseline: "a", Profit: 30}, {Baseline: "b", Profit: 10}, {Baseline: "b", Profit: 10 - 1e-8}}
	for i, want := range []float64{0, 20, 0, 0} {
		if got := CurrentDrawdown(points[:i+1]); got == nil || *got != want {
			t.Fatal(i, got)
		}
	}
}
