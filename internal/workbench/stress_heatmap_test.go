package workbench

import (
	"context"
	"encoding/json"
	"math"
	"reflect"
	"testing"
	"time"
)

func heatLeg(expiry, right string, strike, mark, qty float64) stressContract {
	return stressContract{Expiry: expiry, Right: right, Strike: strike, pmccPosition: pmccPosition{Quantity: qty, Multiplier: 100, Mark: &mark}}
}

func TestHeatCalendar(t *testing.T) {
	a := accountStress{Date: "2026-12-18"}
	a.Contracts = []stressContract{heatLeg("2027-01-15", "C", 100, 5, 3), heatLeg("2027-01-15", "P", 100, 5, -5), heatLeg("2027-01-17", "P", 100, 5, 1), heatLeg("2027-01-18", "P", 100, 5, 1)}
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
		legs       []stressContract
		row, days  int
		want       float64
	}{
		{700, 70, []stressContract{heatLeg("2026-01-08", "C", 720, 3, -1)}, 20, 7, -4700},
		{700, 70, []stressContract{heatLeg("2026-01-08", "C", 720, 3, -1)}, 20, 30, 300},
		// The second expiry inserts day 20 between the standard offsets.
		{100, 20, []stressContract{heatLeg("2026-01-11", "P", 95, 2, 2), heatLeg("2026-01-21", "C", 100, 2, 1)}, 0, 20, 600},
	} {
		a := accountStress{Spot: tc.spot, Date: "2026-01-01"}
		a.Contracts = tc.legs
		if err := a.calculate(context.Background(), tc.span, heatRequest{30, "linear"}); err != nil || a.Covered != len(tc.legs) {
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

func TestHeatAPI(t *testing.T) {
	s, d := stressFixture(t)
	for id, r := range map[string]string{"1": "C", "2": "C", "3": "P", "4": "P"} {
		stressFill(t, s, "A", d.Date, id, id, r, "100")
	}
	if _, err := s.db.Exec("INSERT INTO leaps_daily(date,close) VALUES ('2025-12-18',100)"); err != nil {
		t.Fatal(err)
	}
	read := func(q string) accountStress {
		w := serveAPI(t, s, "GET", "/api/risk/stress?account=A&"+q, "")
		var a accountStress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return a
	}
	grid := read("view=heatmap")
	curve := read("range=.2")
	if grid.Date != d.Date || grid.NAV != nil || len(grid.Columns) != 11 || grid.Covered != 4 || len(grid.Points) != 231 || !reflect.DeepEqual(curve.Points, grid.Points[:21]) {
		t.Fatal(grid.Columns)
	}
	for i, c := range grid.Contracts {
		if !reflect.DeepEqual(c.Changes[:21], curve.Contracts[i].Changes) || c.Changes[10] != 0 {
			t.Fatal(c.ID)
		}
	}
	for i, p := range grid.Points {
		sum := 0.
		for _, c := range grid.Contracts {
			sum += c.Changes[i]
		}
		if sum != p.Change || p.Invalid != "" {
			t.Fatal(i)
		}
	}
	for _, q := range []string{"days=0", "days=31", "path=bad", "range=.07", "amount=10", "days=30&days=90"} {
		if w := serveAPI(t, s, "GET", "/api/risk/stress?account=A&view=heatmap&"+q, ""); w.Code != 400 {
			t.Fatal(q)
		}
	}
	pos := d.Positions["1"]
	pos.Mark = nil
	d.Positions["1"] = pos
	for _, n := range []int{3, 0} {
		if n == 0 {
			d.Positions = nil
			d.Date = "2025-12-19"
		}
		if err := s.savePMCCFlex(context.Background(), []pmccPositionDay{d}, nil); err != nil {
			t.Fatal(err)
		}
		got := read("view=heatmap")
		if got.Covered != n || got.Date != d.Date || (n == 0) != (len(got.Points) == 0) {
			t.Fatal(got.Covered, got.Date)
		}
	}
}

func TestHeatDense(t *testing.T) {
	a := accountStress{Date: "2026-01-01", Spot: 100}
	for i := 1; i <= 36; i++ {
		a.Contracts = append(a.Contracts, heatLeg(time.Date(2026, 1, 1+i*10, 0, 0, 0, 0, time.UTC).Format(time.DateOnly), "C", 100, 6, 1))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	clone := a
	if err := clone.calculate(ctx, 20, heatRequest{365, "linear"}); err != context.Canceled {
		t.Fatal(err)
	}
	start := time.Now()
	if err := a.calculate(context.Background(), 20, heatRequest{365, "linear"}); err != nil {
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
		a := accountStress{Date: "2026-01-01", Spot: 700}
		a.Contracts = []stressContract{heatLeg("2026-01-08", "C", 720, 3, -1)}
		if err := a.calculate(context.Background(), 70, heatRequest{30, tc.path}); err != nil {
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
		want   []balanceBand
	}{
		{[]float64{100, -100, 100}, []balanceBand{{.5, .5}, {1.5, 1.5}}},
		{[]float64{-25, 75}, []balanceBand{{.25, .25}}},
		{[]float64{1, 2}, nil},
		{[]float64{-1, math.NaN(), 1}, nil},
		{[]float64{1, 0, -1}, []balanceBand{{1, 1}}},
		{[]float64{0, 0, 0, 1, 0}, []balanceBand{{0, 2}, {4, 4}}},
	} {
		var points []stressPoint
		for i, v := range tc.values {
			p := stressPoint{Spot: float64(i), Change: v}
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
