package workbench

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"testing"
)

func TestBudgetAccount(t *testing.T) {
	s, _ := stressFixture(t)
	if _, err := s.db.Exec("INSERT INTO ibkr_daily_nav VALUES ('B','2025-12-18','USD',10000,'test')"); err != nil {
		t.Fatal(err)
	}
	call := func(id, body string, status int) any {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "POST"
		}
		w := serveAPI(t, s, method, "/api/risk/budget?currency=USD&account="+id, body)
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
		var out map[string]any
		if status == 200 && json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatal(w.Body.String())
		}
		return out["floor"]
	}
	call("A", `{"floor":"123.04"}`, 204)
	for _, bad := range []string{"-1", "12.333", "NaN", "1000000000000", ""} {
		call("A", `{"floor":"`+bad+`"}`, 400)
	}
	if call("A", "", 200) != 12304. || call("B", "", 200) != nil {
		t.Fatal("isolation")
	}
	call("A", `{"floor":"0"}`, 204)
	if call("A", "", 200) != 0. {
		t.Fatal("zero")
	}
	call("A", `{"clear":true}`, 204)
	if call("A", "", 200) != nil {
		t.Fatal("clear")
	}
	call("C", "", 400)
}
func TestBudgetWarning(t *testing.T) {
	p := []ibkrAdjustedPoint{{ibkrNAVPoint: ibkrNAVPoint{Date: "2025-12-17", NAV: 100}}, {ibkrNAVPoint: ibkrNAVPoint{Date: "2025-12-18", NAV: 80}}}
	for _, flow := range []float64{-20, 20} {
		p[1].NAV = 100 + flow
		p[1].Deposits = max(flow, 0)
		p[1].Withdrawals = max(-flow, 0)
		if w := budgetDrawdown(p, p[1].Date); w == nil || w.Loss != 0 {
			t.Fatal(w)
		}
	}
	p[1].NAV = 100
	if w := budgetDrawdown(p, p[1].Date); w == nil || !w.Alert || math.Abs(w.Loss-.2) > 1e-10 {
		t.Fatal(w)
	}
	if budgetDrawdown(p, "2025-12-19") != nil {
		t.Fatal("stale")
	}
	p[0].Date = "2025-12-16"
	if budgetDrawdown(p, p[1].Date) != nil {
		t.Fatal("gap")
	}
}

func TestBudgetFixedShocks(t *testing.T) {
	a := accountStress{Date: "2026-01-01", Spot: 100}
	a.Contracts = []stressContract{heatLeg("2026-01-11", "P", 95, 2, -2), heatLeg("2026-05-21", "C", 100, 6, 1)}
	a.Contracts[0].Multiplier = 50
	b := accountStress{Date: a.Date, Spot: a.Spot}
	b.Contracts = append([]stressContract(nil), a.Contracts...)
	a.priceBudget()
	if err := b.calculate(context.Background(), 10, heatRequest{90, "linear"}); err != nil || a.Covered != 2 || b.Covered != 2 {
		t.Fatal(err, a, b)
	}
	for j, col := range a.Columns {
		k := slices.IndexFunc(b.Columns, func(other stressColumn) bool { return col.Days == other.Days })
		if k < 0 || col.Date != b.Columns[k].Date {
			t.Fatal(col)
		}
		for i, c := range a.Contracts {
			if math.Abs(c.Changes[j]-b.Contracts[i].Changes[k*21]) > 1e-6 {
				t.Fatal(j, i, c)
			}
		}
	}
}
