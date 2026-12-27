package workbench

import (
	"context"
	"encoding/json"

	"testing"

	"huikan/internal/risk"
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

func TestBudgetLatestCompleteSession(t *testing.T) {
	s, day := stressFixture(t)
	const target = "2025-12-22"
	if err := risk.SetFloor(context.Background(), s.db, "A", "0", false); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		out, err := s.valuation().Budget(context.Background(), "A", target)
		if err != nil {
			t.Fatal(err)
		}
		got := out.Fallback
		if want == target {
			if got != nil {
				t.Fatal("stale after refresh")
			}
			got = out.Stress
		}
		if got == nil {
			t.Fatal("missing valuation", want)
		}
		if got.Date != want || got.Covered != 1 || len(got.Points) != 3 || got.NAV == nil || *got.NAV != map[string]float64{target: 9000, "2025-12-19": 11000, "2025-12-18": 12000}[want] {
			t.Fatal(want, got)
		}
	}
	stressFill(t, s, "A", day.Date, "1", "open", "C", "100")
	for _, id := range []string{"2", "3", "4"} {
		delete(day.Positions, id)
	}
	save := func(date string, nav int) {
		t.Helper()
		day.Date = date
		if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{day}, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("INSERT INTO ibkr_daily_nav VALUES ('A',?,'USD',?,'test')", date, nav); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec("INSERT INTO leaps_daily(date,close) VALUES (?,100)", date); err != nil {
			t.Fatal(err)
		}
	}
	save(day.Date, 12000)
	save("2025-12-19", 11000)
	save("2025-12-20", 13000)
	check("2025-12-19")
	if _, err := s.db.Exec("UPDATE leaps_daily SET close=500 WHERE date='2025-12-19'"); err != nil {
		t.Fatal(err)
	}
	check("2025-12-18")
	save(target, 9000)
	check(target)
}
