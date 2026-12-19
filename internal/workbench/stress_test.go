package workbench

import (
	"context"
	"encoding/json"
	"math"
	"path/filepath"
	"testing"
)

func stressFixture(t *testing.T) (*service, pmccPositionDay) {
	t.Helper()
	db, err := openDatabase(filepath.Join(t.TempDir(), "stress.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &service{db: db}
	mark := 10.0
	day := pmccPositionDay{Account: "A", Date: "2025-12-18", Positions: map[string]pmccPosition{}}
	for id, n := range map[string]float64{"1": 1, "2": -2, "3": 3, "4": -4} {
		day.Positions[id] = pmccPosition{Quantity: n, Mark: &mark, Multiplier: 100}
	}
	if err := s.savePMCCFlex(context.Background(), []pmccPositionDay{day}, nil); err != nil {
		t.Fatal(err)
	}
	return s, day
}

func stressFill(t *testing.T, s *service, account, date, id, trade, right, strike string) {
	t.Helper()
	raw, _ := json.Marshal(ibkrExecution{Account: account, Contract: id, Category: "OPT", Currency: "USD", Position: "O", Underlying: "SPY", Expiry: "20261218", Right: right, Strike: strike, Multiplier: "100", Quantity: "33", Price: "22"})
	if _, err := s.db.Exec("INSERT INTO ibkr_trade_executions VALUES ('fixture',?,?,?,?)", account, trade, date, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestStressContractResolution(t *testing.T) {
	s, d := stressFixture(t)
	read := func() stressBook {
		tx, err := s.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		snapshots, err := readPMCCPositionDays(context.Background(), tx, d.Date)
		if err != nil {
			t.Fatal(err)
		}
		book, err := readStressBook(context.Background(), tx, snapshots["A"])
		if err != nil {
			t.Fatal(err)
		}
		return book
	}
	raw := func() string {
		var payload string
		if err := s.db.QueryRow("SELECT payload FROM pmcc_position_days").Scan(&payload); err != nil {
			t.Fatal(err)
		}
		return payload
	}
	original := raw()
	stressFill(t, s, "B", d.Date, "1", "other", "P", "12")
	stressFill(t, s, "A", "2025-12-19", "2", "later", "P", "12")
	if len(read().Unknown) != 4 {
		t.Fatal("cross-account or future match")
	}
	for id, right := range map[string]string{"1": "C", "2": "C", "3": "P", "4": "P"} {
		stressFill(t, s, "A", d.Date, id, id, right, "100")
	}
	stressFill(t, s, "A", d.Date, "1", "duplicate", "C", "100.0")
	b := read()
	if len(b.Contracts) != 4 || len(b.Unknown) != 0 || raw() != original {
		t.Fatal(b)
	}
	for _, c := range b.Contracts {
		if c.Reason != "" || c.Quantity != d.Positions[c.ID].Quantity || *c.Mark != 10 || c.Multiplier != 100 {
			t.Fatal(c)
		}
	}
	stressFill(t, s, "A", d.Date, "2", "conflict", "P", "120")
	pos := d.Positions["3"]
	pos.Multiplier = 10
	d.Positions["3"] = pos
	if err := s.savePMCCFlex(context.Background(), []pmccPositionDay{d}, nil); err != nil {
		t.Fatal(err)
	}
	b = read()
	if len(b.Contracts) != 4 || b.Contracts[1].Reason == "" || b.Contracts[2].Reason == "" {
		t.Fatal(b)
	}
}

func TestAccountStress(t *testing.T) {
	s, d := stressFixture(t)
	for id, right := range map[string]string{"1": "C", "2": "C", "3": "P", "4": "P"} {
		stressFill(t, s, "A", d.Date, id, id, right, "100")
	}
	exec := func(query string) {
		t.Helper()
		if _, err := s.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO ibkr_daily_nav VALUES ('A','2025-12-18','USD',10000,'test')")
	exec("INSERT INTO leaps_daily(date,close) VALUES ('2025-12-18',100)")
	read := func(q string) accountStress {
		t.Helper()
		w := serveAPI(t, s, "GET", "/api/risk/stress?"+q, "")
		var a accountStress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal(w.Body.String())
		}
		return a
	}
	snapshot := func() string {
		t.Helper()
		var raw string
		if err := s.db.QueryRow(`SELECT (SELECT group_concat(payload) FROM pmcc_position_days) ||
            (SELECT group_concat(payload) FROM (SELECT payload FROM ibkr_trade_executions ORDER BY trade_id))`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		return raw
	}
	before := snapshot()
	a := read("account=A")
	if a.Date != d.Date || a.Covered != 4 || len(a.Points) != 21 || a.Base != -2000 || a.Points[5].Spot != 95 || a.NAV == nil || *a.NAV != 10000 {
		t.Fatal(a)
	}
	narrow := read("account=A&range=.05")
	read("account=A&view=heatmap")
	if snapshot() != before {
		t.Fatal("stress read altered source data")
	}
	for i, c := range a.Contracts {
		u := narrow.Contracts[i].Unit
		m, err := c.calibrate(a.Date, a.Spot)
		if err != nil || u == nil {
			t.Fatal(err, c.ID)
		}
		v := m.option.Valuation(a.Spot, m.iv)
		scale := c.Quantity * c.Multiplier
		if u.Delta != v.Delta || u.Theta != v.Theta || math.Abs(u.Down*scale-c.Changes[0]) > 1e-7 || math.Abs(u.Up*scale-c.Changes[20]) > 1e-7 {
			t.Fatal(c.ID, u)
		}
	}
	for i, p := range a.Points {
		var legs, groups float64
		for _, c := range a.Contracts {
			legs += c.Changes[i]
		}
		for _, g := range p.Groups {
			groups += g
		}
		if math.Abs(legs-p.Change) > 1e-8 || math.Abs(groups-p.Change) > 1e-8 || p.Total != a.Base+p.Change {
			t.Fatal(p)
		}
	}
	if a.Points[10].Change != 0 || a.Points[5].Groups["Short Call"] <= 0 || a.Points[5].Groups["Short Put"] >= 0 {
		t.Fatal(a.Points[5])
	}
	exec(`INSERT INTO pmcc_strategies(payload) VALUES ('{"name":"test","legs":["1"]}')`)
	b := read("account=A&amount=10&currency=EUR")
	if b.NAV != nil || len(b.Points) != 21 || b.Points[5].Change != a.Points[5].Change {
		t.Fatal(b)
	}
	if read("account=B").Covered != 0 {
		t.Fatal("wrong account")
	}
	for _, q := range []string{"range=0", "range=NaN", "amount=100", "range=0.2&amount=5", "range=1"} {
		if w := serveAPI(t, s, "GET", "/api/risk/stress?account=A&"+q, ""); w.Code != 400 {
			t.Fatal(q, w.Code)
		}
	}
	pos := d.Positions["4"]
	pos.Mark = nil
	d.Positions["4"] = pos
	save := func() {
		if err := s.savePMCCFlex(context.Background(), []pmccPositionDay{d}, nil); err != nil {
			t.Fatal(err)
		}
	}
	save()
	partial := read("account=A")
	if partial.Covered != 3 || len(partial.Contracts) != 4 || partial.Contracts[3].Unit != nil || partial.Base != 2000 {
		t.Fatal(partial)
	}
	d.Date = "2025-12-19"
	d.Positions = nil
	save()
	if empty := read("account=A"); empty.Covered != 0 || empty.Date != d.Date || empty.Message == "" {
		t.Fatal(empty)
	}
}
