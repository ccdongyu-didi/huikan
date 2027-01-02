package workbench

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"huikan/internal/ingestion"
	"huikan/internal/market"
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
	if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{day}, nil); err != nil {
		t.Fatal(err)
	}
	return s, day
}

func stressFill(t *testing.T, s *service, account, date, id, trade, right, strike string) {
	t.Helper()
	raw, _ := json.Marshal(ingestion.Execution{Account: account, Contract: id, Category: "OPT", Currency: "USD", Position: "O", Underlying: "SPY", Expiry: "20261218", Right: right, Strike: strike, Multiplier: "100", Quantity: "33", Price: "22"})
	if _, err := s.db.Exec("INSERT INTO ibkr_trade_executions VALUES ('fixture',?,?,?,?)", account, trade, date, string(raw)); err != nil {
		t.Fatal(err)
	}
}

func TestStressContractResolution(t *testing.T) {
	s, d := stressFixture(t)
	read := func() stressBook {
		a, err := s.queries().Snapshot(context.Background(), "A", "USD", d.Date, "")
		if err != nil {
			t.Fatal(err)
		}
		return a.Book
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
	if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{d}, nil); err != nil {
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
		v, err := c.Valuation(a.Date, a.Spot)
		if err != nil || u == nil {
			t.Fatal(err, c.ID)
		}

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
		if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{d}, nil); err != nil {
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

func TestStressSelectsSnapshotUnderlyings(t *testing.T) {
	mockQuotes(t, snapshotHTTP)
	s, day := stressFixture(t)
	for id, symbol := range map[string]string{"1": "MSFT", "2": "QQQ", "3": "MSFT", "4": "SPY"} {
		pos := day.Positions[id]
		pos.PositionDetails = PositionDetails{Symbol: symbol, PutCall: "C", Expiry: "2026-12-18", Strike: 100}
		day.Positions[id] = pos
	}
	save := func() {
		t.Helper()
		if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{day}, nil); err != nil {
			t.Fatal(err)
		}
	}
	save()
	key := market.NewRange("MSFT", "2025-11-18", day.Date)
	quotes.Primary.Store(key, []spyCandle{{Date: day.Date, Close: 100}}, time.Now())
	read := func(query string) accountStress {
		t.Helper()
		w := serveAPI(t, s, "GET", "/api/risk/stress?account=A&view=heatmap"+query, "")
		var a accountStress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal(w.Body.String())
		}
		return a
	}
	if _, err := s.db.Exec("INSERT INTO leaps_daily(date,close) VALUES ('2025-12-18',101)"); err != nil {
		t.Fatal(err)
	}
	if a := read(""); a.Symbol != "SPY" || a.Spot != 101 || a.Covered != 1 || !slices.Equal(a.Symbols, []string{"MSFT", "QQQ", "SPY"}) {
		t.Fatal(a.Book)
	}
	if a := read("&symbol=msft"); a.Symbol != "MSFT" || a.Covered != 2 || a.Base != 4000 || a.Spot != 100 || len(a.Columns) == 0 || len(a.Unknown) != 0 {
		t.Fatal(a.Book)
	}
	if a := read("&symbol=NVDA"); len(a.Contracts) != 0 || a.Spot != 0 || a.Message == "" {
		t.Fatal(a.Book)
	}
	delete(day.Positions, "4")
	save()
	if a := read(""); a.Symbol != "MSFT" || a.Covered != 2 {
		t.Fatal(a.Book)
	}
	budget, err := s.queries().Snapshot(context.Background(), "A", "USD", day.Date, "SPY")
	if err != nil || len(budget.Contracts) != 0 {
		t.Fatal("fixed budget included other symbols")
	}
	stressFill(t, s, "A", day.Date, "1", "conflicting", "C", "100")
	if a := read("&symbol=MSFT"); a.Covered != 1 || len(a.Unknown) != 1 || a.Contracts[0].ID != "3" {
		t.Fatal(a.Book)
	}
}

func TestStressCboeSameSessionAfterTwoProviderFailures(t *testing.T) {
	s, day := stressFixture(t)
	for id := range day.Positions {
		stressFill(t, s, "A", day.Date, id, id, "C", "100")
	}
	t.Setenv("NO_PROXY", "*")
	var yahoo, cboe int
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.nasdaq.com":
			return nil, io.ErrUnexpectedEOF
		case "query1.finance.yahoo.com":
			yahoo++
			if deadline, ok := r.Context().Deadline(); !ok || time.Until(deadline) > 4*time.Second {
				t.Error("Yahoo request did not reserve time for Cboe")
			}
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
		case "cdn.cboe.com":
			cboe++
			if !strings.HasSuffix(r.URL.Path, "/SPY.json") {
				t.Fatal(r.URL.Path)
			}
			const body = `{"symbol":"SPY","data":[
				{"date":"2025-12-19","open":110,"high":120,"low":100,"close":115},
				{"date":"2025-12-18","open":98,"high":104,"low":95,"close":100},
				{"date":"2025-12-17","open":96,"high":103,"low":93,"close":99}
			]}`
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
		t.Fatal("unexpected provider", r.URL.Host)
		return nil, io.ErrUnexpectedEOF
	})})
	read := func() {
		t.Helper()
		w := serveAPI(t, s, "GET", "/api/risk/stress?account=A&view=heatmap&days=30&path=linear", "")
		var a accountStress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil || a.Date != day.Date ||
			a.Source != "Cboe" || a.Spot != 100 || a.Covered != 4 || len(a.Columns) == 0 || a.Columns[0].Date != day.Date {
			t.Fatalf("status=%d date=%s source=%s spot=%v covered=%d message=%s", w.Code, a.Date, a.Source, a.Spot, a.Covered, a.Message)
		}
	}
	read()
	if yahoo != 1 || cboe != 1 {
		t.Fatalf("Yahoo requests=%d Cboe requests=%d", yahoo, cboe)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM market_closes WHERE symbol='SPY' AND source='Cboe'").Scan(&n); err != nil || n != 2 {
		t.Fatal("expected only completed candles within the requested range", n, err)
	}
	mockOfflineQuotes(t)
	read()
}

func TestStressFallbackUsesPersistedSession(t *testing.T) {
	s, d := stressFixture(t)
	for id := range d.Positions {
		stressFill(t, s, "A", d.Date, id, id, "C", "100")
	}
	latest := d
	latest.Date = "2025-12-19"
	if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{latest}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec("INSERT INTO ibkr_daily_nav VALUES ('A','2025-12-18','USD',10000,'test'),('A','2025-12-19','USD',12000,'test')"); err != nil {
		t.Fatal(err)
	}
	key := market.NewRange("SPY", "2025-11-19", latest.Date)
	mockOfflineQuotes(t)
	for _, cache := range []*market.CandleCache{&quotes.Primary, &quotes.Yahoo} {
		cache.Store(key, []spyCandle{{Date: d.Date, Close: 100}}, time.Now())
	}
	read := func() accountStress {
		w := serveAPI(t, s, "GET", "/api/risk/stress?account=A&view=heatmap&days=30&path=linear", "")
		var a accountStress
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &a) != nil {
			t.Fatal(w.Body.String())
		}
		return a
	}
	a := read()
	if a.Date != d.Date || a.Target != latestCompletedSession() || a.Spot != 100 || a.Covered != 4 || a.NAV == nil || *a.NAV != 10000 || len(a.Columns) == 0 || a.Columns[0].Date != d.Date || !strings.Contains(a.FallbackReason, "缺少 2025-12-19 的 SPY 收盘价") {
		t.Fatalf("fallback: %s %d %s", a.Date, a.Covered, a.FallbackReason)
	}
	var source string
	if err := s.db.QueryRow("SELECT source FROM market_closes WHERE symbol='SPY' AND session=?", d.Date).Scan(&source); err != nil || source != "Nasdaq" {
		t.Fatal(source, err)
	}
	if err := s.marketStore().SaveCloses(context.Background(), key, []spyCandle{{Date: latest.Date, Close: 101}}, "Yahoo Finance"); err != nil {
		t.Fatal(err)
	}
	if a = read(); a.Date != latest.Date || a.Spot != 101 || a.Covered != 4 || *a.NAV != 12000 {
		t.Fatal(a.Date, a.Spot, a.Covered)
	}
	latest.Positions = map[string]pmccPosition{}
	if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{latest}, nil); err != nil {
		t.Fatal(err)
	}
	if a = read(); a.Date != latest.Date || a.Covered != 0 || len(a.Points) != 0 {
		t.Fatal("empty snapshot resurrected historical holdings")
	}
}
