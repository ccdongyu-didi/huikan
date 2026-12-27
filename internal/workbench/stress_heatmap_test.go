package workbench

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
)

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
		if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{d}, nil); err != nil {
			t.Fatal(err)
		}
		got := read("view=heatmap")
		if got.Covered != n || got.Date != d.Date || (n == 0) != (len(got.Points) == 0) {
			t.Fatal(got.Covered, got.Date)
		}
	}
}
