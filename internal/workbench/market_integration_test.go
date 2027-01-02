package workbench

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"huikan/internal/market"
	"huikan/internal/risk"
	"huikan/internal/riskapp"
)

func quoteTime(date string) time.Time {
	v, _ := time.Parse(time.DateOnly, date)
	return v.Add(22 * time.Hour)
}
func marketSQL(t *testing.T, s *service, q string, args ...any) {
	t.Helper()
	if _, err := s.db.Exec(q, args...); err != nil {
		t.Fatal(err)
	}
}
func countCloses(t *testing.T, s *service, want int) {
	t.Helper()
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM market_closes").Scan(&n); err != nil || n != want {
		t.Fatal(n, want, err)
	}
}
func datedBook(t *testing.T, s *service, day pmccPositionDay, date string, partial bool, nav int) {
	t.Helper()
	day.Date = date
	mark := 10.0
	for id, pos := range day.Positions {
		pos.PositionDetails = PositionDetails{Symbol: "SPY", PutCall: "C", Expiry: "2027-12-17", Strike: 100}
		pos.Mark = &mark
		if partial && id == "4" {
			pos.Mark = nil
		}
		day.Positions[id] = pos
	}
	if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{day}, nil); err != nil {
		t.Fatal(err)
	}
	if err := risk.SetFloor(context.Background(), s.db, "A", "0", false); err != nil {
		t.Fatal(err)
	}
	marketSQL(t, s, "INSERT INTO ibkr_daily_nav VALUES ('A',?,'USD',?,'test')", date, nav)
}
func quoteAPI(t *testing.T, s *service, path, body string, v any) {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	w := serveAPI(t, s, method, "/api/"+path, body)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), v) != nil {
		t.Fatalf("%s %d %.250s", path, w.Code, w.Body.String())
	}
}

const budgetEndpoint = "risk/budget?account=A&currency=USD"
const stressEndpoint = "risk/stress?account=A&symbol=SPY"

func TestCloseAcquisitionAndRestart(t *testing.T) {
	s, _ := stressFixture(t)
	now := quoteTime("2025-12-18").Add(-65 * time.Minute)
	price := 99.
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return dailyResponse("SPY", "Nasdaq", "2025-12-18", price, r)
	})})
	quotes.Clock = func() time.Time { return now }
	ctx := context.Background()
	closePrice := func() (market.CloseResult, error) {
		return s.marketStore().LookupClose(ctx, ctx, "SPY", "2025-12-18", now)
	}
	if _, err := closePrice(); err == nil {
		t.Fatal("accepted open day")
	}
	key := market.RecentSPY(now)
	key.To = "2025-12-18"
	if rows := quotes.Chart(ctx, key, key.From, now).Candles; len(rows) != 0 {
		t.Fatal(rows)
	}
	countCloses(t, s, 0)
	now = now.Add(10 * time.Minute)
	price = 102
	demo := s.marketStore()
	demo.ReadOnly = true
	if p, _, err := demo.SessionClose(ctx, ctx, "SPY", key.To); err != nil || p != 102 {
		t.Fatal(p, err)
	}
	now = now.Add(31 * time.Minute)
	price = 0
	if v, err := closePrice(); err != nil || v.Price != 102 || !v.Stale || v.Persistence != "none" {
		t.Fatal(v, err)
	}
	countCloses(t, s, 0)
	price = 102
	now = now.Add(time.Minute)
	if v, err := closePrice(); err != nil || v.Price != 102 || v.Stale || v.Persistence != "saved" {
		t.Fatal(v, err)
	}
	mockOfflineQuotes(t)
	if v, err := closePrice(); err != nil || v.Price != 102 || v.Persistence != "stored" {
		t.Fatal(v, err)
	}
}

func TestMarketValuationFailures(t *testing.T) {
	s, day := stressFixture(t)
	datedBook(t, s, day, day.Date, false, 12345)
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.nasdaq.com" {
			return nil, io.ErrUnexpectedEOF
		}
		return marketResponse(`{"data":{"symbol":"SPY","tradesTable":{"rows":[{"date":"12/17/2025","open":"98","low":"97","high":"100","close":"99"},{"date":"12/18/2025","open":"100","low":"99","high":"103","close":"102"}]}}}`), nil
	})})
	quotes.Clock = func() time.Time { return quoteTime(day.Date) }
	marketSQL(t, s, `CREATE TRIGGER fail_save BEFORE INSERT ON market_closes WHEN NEW.session='2025-12-18' BEGIN SELECT RAISE(ABORT,'private'); END`)
	var a risk.Stress
	var b riskapp.BudgetReport
	quoteAPI(t, s, stressEndpoint, "", &a)
	quoteAPI(t, s, budgetEndpoint, "", &b)
	for _, v := range []*risk.Stress{&a, b.Stress} {
		if v == nil || v.QuoteStatus == nil || v.QuoteStatus.Persistence != "failed" || v.Covered != 4 || v.Spot != 102 || v.Message != "" || v.Source != "Nasdaq" {
			t.Fatalf("save failure %+v", v)
		}
	}
	countCloses(t, s, 0)
	marketSQL(t, s, "DROP TRIGGER fail_save")
	// An executed statement alone cannot prove the final price and source.
	marketSQL(t, s, `CREATE TRIGGER lose_target AFTER INSERT ON market_closes WHEN NEW.session='2025-12-18'
		BEGIN DELETE FROM market_closes WHERE session=NEW.session AND symbol=NEW.symbol; END`)
	ctx := context.Background()
	if v, err := s.marketStore().LookupClose(ctx, ctx, "SPY", day.Date, quotes.Now()); err == nil || v.Reason != "read_failed" || v.Price != 0 {
		t.Fatal("accepted unverifiable write", v, err)
	}
	countCloses(t, s, 0)
	marketSQL(t, s, "DROP TRIGGER lose_target")
	quoteAPI(t, s, stressEndpoint, "", &a)
	countCloses(t, s, 2)
	marketSQL(t, s, "DROP TABLE leaps_daily")
	a = risk.Stress{}
	b = riskapp.BudgetReport{}
	quoteAPI(t, s, stressEndpoint, "", &a)
	quoteAPI(t, s, budgetEndpoint, "", &b)
	for _, v := range []*risk.Stress{&a, b.Stress} {
		if v == nil || v.QuoteStatus == nil || v.QuoteStatus.Reason != "read_failed" || v.Covered != 0 || v.Spot != 0 || !strings.Contains(v.Message, "本地行情读取异常") {
			t.Fatalf("read failure %+v", v)
		}
	}
	if b.NAV == nil || *b.NAV != 12345 || b.Fallback != nil {
		t.Fatal(b)
	}
}

func TestMarketValuationFallback(t *testing.T) {
	s, day := stressFixture(t)
	const target = "2025-12-22"
	mockOfflineQuotes(t)
	quotes.Clock = func() time.Time { return quoteTime(target) }
	datedBook(t, s, day, day.Date, false, 12000)
	datedBook(t, s, day, "2025-12-19", true, 11000)
	datedBook(t, s, day, target, false, 9000)
	marketSQL(t, s, "INSERT INTO market_closes VALUES ('SPY','2025-12-19',100,'Nasdaq'),('SPY','2025-12-18',100,'Nasdaq')")
	var a risk.Stress
	var b riskapp.BudgetReport
	quoteAPI(t, s, stressEndpoint, "", &a)
	quoteAPI(t, s, budgetEndpoint, "", &b)
	if a.Target != target || a.Date != "2025-12-19" || a.Covered != 3 || len(a.Contracts) != 4 || !strings.Contains(a.FallbackReason, target) {
		t.Fatalf("stress %+v", a)
	}
	if b.Target != target || b.Date != target || b.Account != "A" || b.NAV == nil || *b.NAV != 9000 || b.Stress == nil || b.Stress.Message == "" || b.Fallback == nil || b.Fallback.Date != day.Date || b.Fallback.Covered != 4 {
		t.Fatalf("budget %+v / %+v", b, b.Fallback)
	}
	ctx := context.Background()
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
	defer cancel()
	if p, _, err := s.marketStore().SessionClose(ctx, expired, "SPY", day.Date); err != nil || p != 100 {
		t.Fatal(p, err)
	}
	app := s.valuation()
	var deadline time.Time
	calls := 0
	original := app.Close
	app.Close = func(ctx, network context.Context, symbol, date string) (risk.Quote, error) {
		calls++
		d, ok := network.Deadline()
		if !ok || time.Until(d) > 10*time.Second || (!deadline.IsZero() && !d.Equal(deadline)) || s.db.Stats().InUse != 0 {
			t.Fatal(d, deadline, s.db.Stats())
		}
		deadline = d
		return original(ctx, network, symbol, date)
	}
	if _, err := app.Budget(ctx, "A", target); err != nil || calls < 2 {
		t.Fatal(err, calls)
	}
}

func TestMarketBudgetStopsAtLatestEmptySnapshot(t *testing.T) {
	const target = "2025-12-22"
	for _, tc := range []struct{ name, empty, nav string }{
		{"late NAV", target, "2025-12-18"},
		{"older empty snapshot", "2025-12-19", target},
		{"aligned", target, target},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, day := stressFixture(t)
			mockOfflineQuotes(t)
			quotes.Clock = func() time.Time { return quoteTime(target) }
			datedBook(t, s, day, day.Date, false, 13000)
			marketSQL(t, s, "INSERT INTO market_closes VALUES ('SPY','2025-12-18',100,'Nasdaq')")
			day.Date, day.Positions = tc.empty, map[string]pmccPosition{}
			if err := s.ingest().SavePositionReport(context.Background(), []pmccPositionDay{day}, nil); err != nil {
				t.Fatal(err)
			}
			wantNAV := 13000.0
			if tc.nav == target {
				wantNAV = 11000
				marketSQL(t, s, "INSERT INTO ibkr_daily_nav VALUES ('A',?,'USD',?,'test')", target, wantNAV)
			}
			var b riskapp.BudgetReport
			var a risk.Stress
			quoteAPI(t, s, budgetEndpoint, "", &b)
			quoteAPI(t, s, stressEndpoint, "", &a)
			if b.Fallback != nil || b.Date != tc.nav || b.NAV == nil || *b.NAV != wantNAV || b.Target != target || b.Stress == nil {
				t.Fatalf("unexpected budget %+v", b)
			}
			for _, v := range []*risk.Stress{&a, b.Stress} {
				if v.Date != tc.empty || len(v.Contracts) != 0 || v.Covered != 0 || !strings.Contains(v.Message, "没有未平仓") {
					t.Fatalf("lost empty snapshot %+v", v)
				}
			}
		})
	}
}

type chartPayload struct {
	Source, MissingSession, Error string
	Sessions                      []string
	Candles                       []market.Candle
	Coverage                      market.Coverage
}

func TestMarketChartCoverage(t *testing.T) {
	var count atomic.Int32
	mode := "empty"
	initClient := func() {
		mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			count.Add(1)
			switch r.URL.Host {
			case "api.nasdaq.com":
				rows := ""
				if mode == "prefetch" {
					rows = `{"date":"03/16/2026","open":"99","high":"99","low":"99","close":"99"}`
				}
				if mode == "partial" || mode == "mixed" {
					rows = `{"date":"03/17/2026","open":"100","high":"101","low":"99","close":"100"},{"date":"03/19/2026","open":"103","high":"104","low":"99","close":"103"}`
				}
				return marketResponse(`{"data":{"symbol":"SPY","tradesTable":{"rows":[` + rows + `]}}}`), nil
			case "query1.finance.yahoo.com":
				if mode == "failed" {
					return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
				}
				if mode == "mixed" {
					return marketResponse(`{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},"timestamp":[1773756000,1773842400],"indicators":{"quote":[{"open":[5,101],"low":[5,100],"high":[5,103],"close":[5,102]}]}}]}}`), nil
				}
				return marketResponse(`{"chart":{"result":[{"meta":{"symbol":"SPY","currency":"USD","dataGranularity":"1d"},"timestamp":[],"indicators":{"quote":[{"close":[]}]}}]}}`), nil
			}
			return marketResponse(`{"symbol":"SPY","data":[]}`), nil
		})})
		quotes.Clock = func() time.Time { return quoteTime("2026-03-19") }
	}
	check := func(path, status string, wantCode int) chartPayload {
		initClient()
		var result chartPayload
		w := httptest.NewRecorder()
		serveSPYHistory(w, httptest.NewRequest("GET", "/api/market/spy?"+path+"&sessions=1", nil))
		if w.Code != wantCode || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Coverage.Status != status {
			t.Fatal(mode, w.Code, w.Body.String())
		}
		return result
	}
	if v := check("from=2026-03-14&to=2026-03-15", "no_sessions", 200); count.Load() != 0 || v.Candles == nil || v.Sessions == nil {
		t.Fatal(v)
	}
	const dates = "from=2026-03-17&to=2026-03-19"
	for _, mode = range []string{"empty", "prefetch"} {
		if v := check(dates, "empty", 200); len(v.Candles) != 0 || len(v.Sessions) != 3 || v.MissingSession != "2026-03-19" {
			t.Fatal(v)
		}
	}
	mode = "partial"
	if v := check(dates, "partial", 200); len(v.Candles) != 2 || v.Source != "Nasdaq" || v.MissingSession != "" || len(v.Coverage.Gaps) != 1 {
		t.Fatal(v)
	}
	mode = "mixed"
	if v := check(dates, "complete", 200); len(v.Candles) != 3 || v.Source != "多来源" || v.Candles[0].Close != 100 || v.Candles[1].Close != 102 || v.Coverage.ByDate["2026-03-18"].Source != "Yahoo Finance" {
		t.Fatal(v)
	}
	mode = "failed"
	if v := check(dates, "empty", 502); v.Error == "" || strings.Contains(v.Error, "http") {
		t.Fatal(v)
	}
}

func TestMarketChartBoundaries(t *testing.T) {
	start := quoteTime("2026-03-23")
	now := start
	var yahoo, other atomic.Int32
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "api.nasdaq.com":
			if !now.Before(start.Add(time.Minute)) {
				return dailyResponse("SPY", "Nasdaq", "2026-03-18", 102, r)
			}
			return marketResponse(`{"data":{"symbol":"SPY","tradesTable":{"rows":[
				{"date":"03/17/2026","open":"100","high":"100","low":"100","close":"100"},
				{"date":"03/19/2026","open":"105","high":"105","low":"105","close":"105"},
				{"date":"03/20/2026","open":"100","high":"100","low":"100","close":"100"},
				{"date":"03/23/2026","open":"103","high":"103","low":"103","close":"103"}
			]}}}`), nil
		case "query1.finance.yahoo.com":
			yahoo.Add(1)
			return &http.Response{StatusCode: 429, Header: http.Header{"Retry-After": {"600"}}, Body: http.NoBody}, nil
		default:
			other.Add(1)
			return marketResponse(`{"symbol":"SPY","data":[]}`), nil
		}
	})})
	quotes.Clock = func() time.Time { return now }
	// Replay the very same handler responses in the embedded UI.
	payloads := map[string]json.RawMessage{}
	get := func(name, from, to string, code int) chartPayload {
		t.Helper()
		w := httptest.NewRecorder()
		serveMarketCandles(w, httptest.NewRequest("GET", "/api/market/candles?symbol=SPY&from="+from+"&to="+to, nil), "")
		var v chartPayload
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatalf("%s %d %s", name, w.Code, w.Body.String())
		}
		payloads[name] = w.Body.Bytes()
		return v
	}
	const wed, thu, mon = "2026-03-18", "2026-03-19", "2026-03-23"
	if v := get("missingPrior", thu, thu, 200); len(v.Candles) != 1 || v.Candles[0].Date != thu || v.Coverage.Status != "complete" {
		t.Errorf("borrowed an earlier close %+v", v)
	}
	if v := get("weekend", mon, mon, 200); len(v.Candles) != 2 || v.Candles[0].Date != "2026-03-20" || len(v.Coverage.ByDate) != 1 {
		t.Errorf("expected only Friday as prefetch %+v", v)
	}
	if yahoo.Load() != 0 || other.Load() != 0 {
		t.Fatal("prefetch triggered fallback")
	}
	for _, v := range []chartPayload{get("limited", wed, wed, 502), get("partial", wed, thu, 200)} {
		if v.Coverage.RetryAt != start.Add(30*time.Second).Format(time.RFC3339) || len(v.Coverage.Gaps) != 1 || v.Coverage.Gaps[0].Reason != "rate_limited" ||
			v.Coverage.Gaps[0].RetryAt != start.Add(10*time.Minute).Format(time.RFC3339) {
			t.Fatal(v)
		}
	}
	var failure struct{ RetryAt string }
	if err := json.Unmarshal(payloads["limited"], &failure); err != nil || failure.RetryAt != start.Add(30*time.Second).Format(time.RFC3339) {
		t.Errorf("single-source throttle delayed all retries: %s", payloads["limited"])
	}
	now = start.Add(time.Minute)
	if v := get("recovered", wed, wed, 200); v.Coverage.Status != "complete" || v.Coverage.RetryAt != "" || v.Source != "Nasdaq" || len(v.Candles) != 2 || v.Candles[1].Close != 102 || yahoo.Load() != 1 {
		t.Fatal(v, yahoo.Load())
	}
	t.Run("Browser", func(t *testing.T) {
		node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
		if node == "" {
			t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
		}
		s, _ := stressFixture(t)
		server := chartBrowserServer(s)
		defer server.Close()
		data, err := json.Marshal(payloads)
		if err != nil {
			t.Fatal(err)
		}
		output, err := exec.Command(node, "market.browser.cjs", server.URL, string(data)).CombinedOutput()
		if err != nil {
			t.Fatal(err, string(output))
		}
	})
}

func TestMarketCrossEntry(t *testing.T) {
	for _, order := range []string{"cbsr", "rsbc", "cbsr-close"} {
		t.Run(order, func(t *testing.T) {
			s, d := stressFixture(t)
			const target = "2026-12-30"
			datedBook(t, s, d, target, false, 11000)
			onlyClose := strings.HasSuffix(order, "-close")
			var n, y, c, v atomic.Int32
			var requests sync.Map
			mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if _, duplicate := requests.LoadOrStore(r.URL.String(), true); duplicate {
					t.Errorf("duplicated public request: %s", r.URL)
				}
				switch r.URL.Host {
				case "api.nasdaq.com":
					n.Add(1)
					return dailyResponse("SPY", "Nasdaq", "2026-12-29", 100, r)
				case "query1.finance.yahoo.com":
					y.Add(1)
					if onlyClose {
						return dailyResponse("SPY", "Yahoo Finance", target, 102, r)
					}
					return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
				case "cdn.cboe.com":
					c.Add(1)
					if onlyClose {
						return marketResponse(`{"symbol":"SPY","data":[]}`), nil
					}
					return dailyResponse("SPY", "Cboe", target, 102, r)
				case "cdn-api.cboe.com":
					v.Add(1)
					return marketResponse("DATE,OPEN,HIGH,LOW,CLOSE\n12/29/2026,20,21,19,20\n"), nil
				}
				return nil, io.ErrUnexpectedEOF
			})})
			quotes.Clock = func() time.Time { return quoteTime(target) }
			source := "Cboe"
			if onlyClose {
				source = "Yahoo Finance"
			}
			for _, entry := range order[:4] {
				switch entry {
				case 'c':
					var chart chartPayload
					quoteAPI(t, s, "market/candles?symbol=SPY", "", &chart)
					if chart.Coverage.ByDate["2026-12-29"].Source != "Nasdaq" || chart.Candles[0].Close != 100 {
						t.Fatal(chart.Source)
					}
					if onlyClose {
						if chart.MissingSession != target {
							t.Fatal(chart.MissingSession)
						}
					} else if chart.Coverage.ByDate[target].Source != "Cboe" || chart.Candles[1].Close != 102 {
						t.Fatal(chart.Candles)
					}
				case 's', 'b':
					var a risk.Stress
					if entry == 'b' {
						var b riskapp.BudgetReport
						quoteAPI(t, s, budgetEndpoint, "", &b)
						if b.Stress == nil {
							t.Fatal(b)
						}
						a = *b.Stress
					} else {
						quoteAPI(t, s, stressEndpoint, "", &a)
					}
					if a.Date != target || a.Source != source || a.Spot != 102 || a.Covered != 4 {
						t.Fatal(a.Date, a.Spot, a.Source, a.Message, a.Covered)
					}
				case 'r':
					var a leapsReport
					quoteAPI(t, s, "leaps/research", `{"mode":"twoYears"}`, &a)
					if a.Current == nil || a.Current.Date != target || *a.Current.Close != 102 || a.CurrentSource != source || a.Series[len(a.Series)-2].Source != "Nasdaq" || a.VIXCoverage.Through != "2026-12-29" {
						t.Fatal(a.Current, a.CurrentSource, a.VIXCoverage)
					}
				}
			}
			t.Logf("Nasdaq=%d Yahoo=%d Cboe=%d VIX=%d", n.Load(), y.Load(), c.Load(), v.Load())
			// The public study now asks for 2000 onward. Chart and valuation
			// share their short request. Only the full-file feeds and a 429
			// cooldown are independent of the study's longer request range.
			wantYahoo := int32(1)
			if onlyClose {
				wantYahoo = 2
			}
			if n.Load() != 4 || y.Load() != wantYahoo || c.Load() != 1 || v.Load() != 1 {
				t.Fatal("unexpected public request ranges")
			}
		})
	}
}

func TestMySQLMarketIsolationAndRollback(t *testing.T) {
	store := disposableMySQL(t)
	space := func(id string) *service {
		db, err := store.Workspace(id)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { db.Close() })
		return &service{db: db}
	}
	a, b := space("market_a"), space("market_b")
	verifyMarketSpaces(t, a, b)
	marketSQL(t, b, `CREATE TRIGGER reject_price BEFORE INSERT ON market_closes FOR EACH ROW BEGIN IF NEW.session='2025-12-18' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'test'; END IF; END`)
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return marketResponse(`{"data":{"symbol":"SPY","tradesTable":{"rows":[{"date":"12/17/2025","open":"98","low":"97","high":"100","close":"99"},{"date":"12/18/2025","open":"100","low":"99","high":"103","close":"102"}]}}}`), nil
	})})
	ctx := context.Background()
	res, err := b.marketStore().LookupClose(ctx, ctx, "SPY", "2025-12-18", quoteTime("2025-12-18"))
	if err != nil || res.Price != 102 || res.Persistence != "failed" {
		t.Fatal(res, err)
	}
	countCloses(t, b, 1)
	marketSQL(t, b, "DROP TRIGGER reject_price")
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			p, _, err := b.marketStore().SessionClose(ctx, ctx, "SPY", "2025-12-18")
			if err != nil || p != 102 {
				t.Error(p, err)
			}
		}()
	}
	wg.Wait()
	countCloses(t, b, 3)
}
func TestMarketSpaceIsolation(t *testing.T) {
	a, _ := stressFixture(t)
	b, _ := stressFixture(t)
	verifyMarketSpaces(t, a, b)
}
func verifyMarketSpaces(t *testing.T, a, b *service) {
	const date = "2026-12-30"
	mockDaily(t, "SPY", "Nasdaq", date, 102)
	quotes.Clock = func() time.Time { return quoteTime(date) }
	marketSQL(t, a, "INSERT INTO leaps_daily(date,close) VALUES (?,110)", date)
	for _, s := range []*service{a, b} {
		marketSQL(t, s, "INSERT INTO ibkr_daily_nav VALUES ('A',?,'USD',1000,'test')", date)
	}
	var wg sync.WaitGroup
	for s, want := range map[*service]float64{a: 110, b: 102} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ctx := context.Background()
			p, _, err := s.marketStore().SessionClose(ctx, ctx, "SPY", date)
			if err != nil || p != want {
				t.Error(p, want, err)
			}
		}()
	}
	wg.Wait()
	countCloses(t, a, 0)
	countCloses(t, b, 1)
}

func TestMarketSignalMiddleGapAndModes(t *testing.T) {
	s, _ := stressFixture(t)
	const target = "2026-12-30"
	var spy, vol atomic.Int32
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cdn-api.cboe.com" {
			vol.Add(1)
			return marketResponse("DATE,OPEN,HIGH,LOW,CLOSE\n12/29/2026,30,31,29,30\n12/30/2026,20,22,18,20\n12/31/2025,18,20,17,18\n"), nil
		}
		spy.Add(1)
		switch r.URL.Host {
		case "api.nasdaq.com":
			return dailyResponse("SPY", "Nasdaq", target, 103, r)
		case "query1.finance.yahoo.com":
			return &http.Response{StatusCode: 429, Body: http.NoBody}, nil
		default:
			return marketResponse(`{"symbol":"SPY","data":[{"date":"2025-12-31","open":96,"high":96,"low":96,"close":96},{"date":"2026-12-29","open":102,"high":102,"low":102,"close":102}]}`), nil
		}
	})})
	quotes.Clock = func() time.Time { return quoteTime(target) }
	s.history = market.NewHistory(quotes, memberFixture(t, "http://localhost").db)
	marketSQL(t, s, "INSERT INTO leaps_daily(date,close,vix) VALUES ('2025-12-31',95,NULL),('2026-12-28',101,NULL),('2026-12-29',NULL,21)")
	read := func(body string) leapsReport {
		var a leapsReport
		quoteAPI(t, s, "leaps/research", body, &a)
		return a
	}
	a := read(`{"mode":"reference"}`)
	if spy.Load() == 0 || vol.Load() != 1 || a.ReferenceData.CloseCount != 1 || !a.PublicVIX || a.Current == nil || a.Current.Date != "2025-12-31" || *a.Current.Close != 96 {
		t.Fatal(spy.Load(), vol.Load(), a.ReferenceData, a.Current)
	}
	for _, body := range []string{`{"mode":"latest"}`, `{"mode":"custom","from":"2026-12-28","to":"2026-12-30"}`, `{"mode":"twoYears"}`} {
		a = read(body)
		n := len(a.Series)
		if n < 3 || a.Current == nil || a.CurrentSource != "Nasdaq" || *a.Current.Close != 103 || *a.Current.VIX != 20 || a.Current.Trend != nil || a.ReferenceData.CloseCount != 1 {
			t.Fatal(a.Current, a.ReferenceData)
		}
		middle := a.Series[n-2]
		if middle.Source != "Cboe" || middle.VIXSource != "Cboe VIX" || *middle.Close != 102 || a.Series[n-3].Source != "" || a.Series[n-3].Close != nil || a.Series[n-4].Close != nil {
			t.Fatal(a.Series[n-4:])
		}
	}
	n, m := spy.Load(), vol.Load()
	a = read(`{"mode":"twoYears","offline":true}`)
	if a.Current == nil || a.Current.Date != target || a.BuiltinThrough == "" || spy.Load() != n || vol.Load() != m {
		t.Fatal(a.Current)
	}
	countCloses(t, s, 0)
}

// Fail after both rows have executed, at the commit boundary. This simulates
// a database-declared rollback, independently of the statement failure above.
type failCommitConnector struct{ path string }

func (f failCommitConnector) Driver() driver.Driver { return fixtureDriver{} }
func (f failCommitConnector) Connect(context.Context) (driver.Conn, error) {
	c, err := f.Driver().Open(f.path)
	if err != nil {
		return nil, err
	}
	return failCommitConn{c}, nil
}

type failCommitConn struct{ driver.Conn }

func (c failCommitConn) Begin() (driver.Tx, error) {
	tx, err := c.Conn.Begin()
	return failCommitTx{tx}, err
}

type failCommitTx struct{ driver.Tx }

func (tx failCommitTx) Commit() error {
	if err := tx.Rollback(); err != nil {
		return err
	}
	return errors.New("synthetic commit error")
}

func TestMarketCommitWarning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "commit.db")
	db, err := openDatabase(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	broken := sql.OpenDB(failCommitConnector{path})
	defer broken.Close()
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return marketResponse(`{"data":{"symbol":"SPY","tradesTable":{"rows":[{"date":"12/17/2025","open":"98","low":"97","high":"100","close":"99"},{"date":"12/18/2025","open":"100","low":"99","high":"103","close":"102"}]}}}`), nil
	})})
	ctx := context.Background()
	s := &service{db: db}
	for _, tc := range []struct {
		db     *sql.DB
		status string
		n      int
	}{{broken, "failed", 0}, {db, "saved", 2}} {
		result, err := (&service{db: tc.db}).marketStore().LookupClose(ctx, ctx, "SPY", "2025-12-18", quoteTime("2025-12-18"))
		if err != nil || result.Price != 102 || result.Persistence != tc.status {
			t.Fatal(result, err)
		}
		countCloses(t, s, tc.n)
	}
}
