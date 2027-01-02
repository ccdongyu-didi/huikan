package risk

import (
	"math"
	"testing"

	"huikan/internal/account"
)

func TestBudgetLatestSnapshotBeforeNAV(t *testing.T) {
	const target = "2025-12-22"
	for _, tc := range []struct {
		name   string
		latest Stress
		stop   bool
	}{
		{"empty", Stress{Date: "2025-12-19"}, true},
		{"missing", Stress{}, false},
		{"unknown", Stress{Date: target, Book: Book{Unknown: []string{"pending"}}}, false},
		{"open", Stress{Date: target, Book: Book{Contracts: []Contract{{ID: "1"}}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checked, searched := false, false
			got, err := SelectBudget(target, "2025-12-18", 10000, func() ([]string, error) {
				searched = true
				return nil, nil
			}, func(date string, historical bool) (Stress, error) {
				if searched || historical || date != target {
					t.Fatal("unexpected snapshot", date, historical)
				}
				checked = true
				return tc.latest, nil
			})
			if err != nil || !checked || searched == tc.stop || (got.Current != nil) != tc.stop {
				t.Fatal(got, checked, searched, err)
			}
		})
	}
}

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
