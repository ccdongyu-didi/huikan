package risk

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
	"time"

	"huikan/internal/positions"
)

func heatLeg(expiry, right string, strike, mark, qty float64) Contract {
	return Contract{Expiry: expiry, Right: right, Strike: strike, Position: positions.Position{Quantity: qty, Multiplier: 100, Mark: &mark}}
}

func TestHeatCalendar(t *testing.T) {
	a := Stress{Date: "2026-12-18"}
	a.Contracts = []Contract{heatLeg("2027-01-15", "C", 100, 5, 3), heatLeg("2027-01-15", "P", 100, 5, -5), heatLeg("2027-01-17", "P", 100, 5, 1), heatLeg("2027-01-18", "P", 100, 5, 1)}
	for days, n := range map[int]int{30: 10, 90: 12, 180: 13, 365: 13} {
		cols := a.timeline(days)
		if len(cols) != n || cols[len(cols)-1].Days != days {
			t.Fatal(cols)
		}
		for _, c := range cols {
			if c.Days == 28 && (c.Expiring != 8 || c.Date != "2027-01-15") {
				t.Fatal(cols)
			}
			if c.Days == 90 && c.Date != "2027-03-18" {
				t.Fatal("DST", c)
			}
		}
	}
}

func TestHeatSettlement(t *testing.T) {
	for _, tc := range []struct {
		spot, span float64
		legs       []Contract
		row, days  int
		want       float64
	}{
		{700, 70, []Contract{heatLeg("2026-01-08", "C", 720, 3, -1)}, 20, 7, -4700},
		{700, 70, []Contract{heatLeg("2026-01-08", "C", 720, 3, -1)}, 20, 30, 300},
		// The second expiry inserts day 20 between the standard offsets.
		{100, 20, []Contract{heatLeg("2026-01-11", "P", 95, 2, 2), heatLeg("2026-01-21", "C", 100, 2, 1)}, 0, 20, 600},
	} {
		a := Stress{Spot: tc.spot, Date: "2026-01-01"}
		a.Contracts = tc.legs
		if err := a.Calculate(context.Background(), tc.span, Grid{30, "linear"}); err != nil || a.Covered != len(tc.legs) {
			t.Fatal(err, a.Contracts)
		}
		found := false
		for i, col := range a.Columns {
			if col.Days != tc.days {
				continue
			}
			found = true
			k := i*21 + tc.row
			if a.Contracts[0].Changes[k] != tc.want || math.Abs(a.Points[k].Settled-a.Points[k].Total) > 1e-7 {
				t.Fatal(a.Points[k])
			}
		}
		if !found || a.Points[31].Change == 0 {
			t.Fatal("missing horizon or flat time value")
		}
	}
}

func TestHeatDense(t *testing.T) {
	a := Stress{Date: "2026-01-01", Spot: 100}
	for i := 1; i <= 36; i++ {
		a.Contracts = append(a.Contracts, heatLeg(time.Date(2026, 1, 1+i*10, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), "C", 100, 6, 1))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clone := a
	if err := clone.Calculate(ctx, 20, Grid{365, "linear"}); err != context.Canceled {
		t.Fatal(err)
	}
	start := time.Now()
	if err := a.Calculate(context.Background(), 20, Grid{365, "linear"}); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(a)
	if err != nil || a.Covered != 36 {
		t.Fatal(err, a.Covered)
	}
	t.Logf("%d cells, %d bytes, %s", len(a.Points), len(body), time.Since(start))
}

func TestHeatPaths(t *testing.T) {
	for _, tc := range []struct {
		path string
		want float64
	}{{"linear", 300}, {"instant", -4700}, {"linear", 300}} {
		a := Stress{Date: "2026-01-01", Spot: 700}
		a.Contracts = []Contract{heatLeg("2026-01-08", "C", 720, 3, -1)}
		if err := a.Calculate(context.Background(), 70, Grid{30, tc.path}); err != nil {
			t.Fatal(err)
		}
		if p := a.Points[len(a.Points)-1]; p.Change != tc.want {
			t.Fatal(tc.path, p)
		}
	}
}

func TestHeatBalance(t *testing.T) {
	for _, tc := range []struct {
		values []float64
		want   []BalanceBand
	}{
		{[]float64{100, -100, 100}, []BalanceBand{{.5, .5}, {1.5, 1.5}}},
		{[]float64{-25, 75}, []BalanceBand{{.25, .25}}},
		{[]float64{1, 2}, nil},
		{[]float64{-1, math.NaN(), 1}, nil},
		{[]float64{1, 0, -1}, []BalanceBand{{1, 1}}},
		{[]float64{0, 0, 0, 1, 0}, []BalanceBand{{0, 2}, {4, 4}}},
	} {
		var points []Point
		for i, v := range tc.values {
			p := Point{Spot: float64(i), Change: v}
			if math.IsNaN(v) {
				p.Invalid = "missing"
			}
			points = append(points, p)
		}
		if got := balanceBands(points); !reflect.DeepEqual(got, tc.want) {
			t.Fatal(tc.values, got)
		}
	}
}
func TestBudgetFixedShocks(t *testing.T) {
	a := Stress{Date: "2026-01-01", Spot: 100}
	a.Contracts = []Contract{heatLeg("2026-01-11", "P", 95, 2, -2), heatLeg("2026-05-21", "C", 100, 6, 1)}
	a.Contracts[0].Multiplier = 50
	b := Stress{Date: a.Date, Spot: a.Spot}
	b.Contracts = append([]Contract(nil), a.Contracts...)
	a.PriceBudget()
	if err := b.Calculate(context.Background(), 10, Grid{90, "linear"}); err != nil || a.Covered != 2 || b.Covered != 2 {
		t.Fatal(err, a, b)
	}
	for j, col := range a.Columns {
		k := slices.IndexFunc(b.Columns, func(other Column) bool { return col.Days == other.Days })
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
