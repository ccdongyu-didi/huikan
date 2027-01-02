package workbench

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"huikan/internal/market"
)

func TestSignalHistoryRepairsOnlyMissingFields(t *testing.T) {
	db := memberFixture(t, "http://localhost").db
	now := quoteTime("2000-01-05")
	// Jan 4 was collected before close: it is not a valid observation.
	if _, e := db.Exec(`INSERT INTO signal_daily(symbol,session,close,source,acquired_ms) VALUES
        ('SPY','2000-01-03',100,'Nasdaq',?),
        ('SPY','2000-01-04',777,'Nasdaq',?),
        ('SPY','2000-01-05',102,'Yahoo Finance',?),
        ('VIX','2000-01-03',18,'Cboe VIX',?),
        ('VIX','2000-01-04',19,'Cboe VIX',?)`,
		now.UnixMilli(), quoteTime("2000-01-03").UnixMilli(), now.UnixMilli(), now.UnixMilli(), now.UnixMilli()); e != nil {
		t.Fatal(e)
	}
	var vix, spy atomic.Int32
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Host {
		case "query1.finance.yahoo.com":
			start, _ := strconv.ParseInt(r.URL.Query().Get("period1"), 10, 64)
			end, _ := strconv.ParseInt(r.URL.Query().Get("period2"), 10, 64)
			if time.Unix(start, 0).UTC().Format(time.DateOnly) != "2000-01-04" || time.Unix(end, 0).UTC().Format(time.DateOnly) != "2000-01-05" {
				t.Errorf("unexpected hole request %s", r.URL)
			}
			if spy.Add(1) > 1 {
				return dailyResponse("SPY", "Yahoo Finance", "2000-01-04", 101, r)
			}
		case "cdn-api.cboe.com":
			vix.Add(1)
			return marketResponse("DATE,OPEN,HIGH,LOW,CLOSE\n01/04/2000,90,99,88,99\n01/05/2000,20,21,19,20\n"), nil
		}
		return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
	})})
	quotes.Clock = func() time.Time { return now }
	history := market.NewHistory(quotes, db)
	read := func() market.HistorySnapshot { return history.Read(context.Background(), now, true) }
	a := read()
	if len(a.SPY.Gaps) != 1 || a.SPY.Gaps[0].Date != "2000-01-04" || a.Days["2000-01-04"].Close != nil ||
		*a.Days["2000-01-03"].Close != 100 || *a.Days["2000-01-04"].VIX != 19 || *a.Days["2000-01-05"].VIX != 20 ||
		!a.Next.Equal(now.Add(time.Minute)) {
		t.Fatal(a.SPY.Gaps, a.Next, a.Days)
	}
	read()
	if spy.Load() != 1 || vix.Load() != 1 {
		t.Fatal(spy.Load(), vix.Load())
	}
	now = a.Next
	b := read()
	if len(b.SPY.Gaps) != 0 || *b.Days["2000-01-04"].Close != 101 || spy.Load() != 2 || vix.Load() != 1 || b.Warning != "" {
		t.Fatal(b, spy.Load(), vix.Load())
	}
	var close float64
	if err := db.QueryRow("SELECT close FROM signal_daily WHERE session='2000-01-04' AND symbol='SPY'").Scan(&close); err != nil || close != 101 {
		t.Fatal(close, err)
	}
}

func TestSignalHistoryStartupAndConcurrency(t *testing.T) {
	db := memberFixture(t, "http://localhost").db
	now := quoteTime("2000-01-03")
	if _, err := db.Exec("INSERT INTO signal_daily VALUES('SPY','2000-01-03',100,'Yahoo Finance',?)", now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	started, release := make(chan struct{}), make(chan struct{})
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return marketResponse("DATE,OPEN,HIGH,LOW,CLOSE\n01/03/2000,18,19,17,18\n"), nil
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})})
	quotes.Clock = func() time.Time { return now }
	history := market.NewHistory(quotes, db)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); history.Maintain(ctx) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("no startup sync")
	}
	offline := history.Read(ctx, now, false)
	if !offline.Pending || *offline.Days["2000-01-03"].Close != 100 {
		t.Fatal(offline)
	}
	waiting, stop := context.WithTimeout(ctx, time.Millisecond)
	defer stop()
	if !history.Read(waiting, now, true).Pending {
		t.Fatal("waiter canceled server sync")
	}
	results := make(chan market.HistorySnapshot, 6)
	for range 6 {
		go func() { results <- history.Read(ctx, now, true) }()
	}
	close(release)
	for range 6 {
		s := <-results
		if s.Pending || s.Days["2000-01-03"].VIX == nil || *s.Days["2000-01-03"].VIX != 18 {
			t.Fatal(s)
		}
	}
	if offline.Days["2000-01-03"].VIX != nil || calls.Load() != 1 {
		t.Fatal("changed published snapshot or duplicated public calls", calls.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("worker leaked")
	}
}

func TestSignalHistorySaveFailure(t *testing.T) {
	db := memberFixture(t, "http://localhost").db
	if _, err := db.Exec(`CREATE TRIGGER reject_vix BEFORE INSERT ON signal_daily WHEN NEW.symbol='VIX' BEGIN SELECT RAISE(ABORT,'forced rollback'); END`); err != nil {
		t.Fatal(err)
	}
	now := quoteTime("2000-01-03")
	mockQuotes(t, &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host == "cdn-api.cboe.com" {
			return marketResponse("DATE,OPEN,HIGH,LOW,CLOSE\n01/03/2000,18,19,17,18\n"), nil
		}
		return dailyResponse("SPY", "Yahoo Finance", "2000-01-03", 100, r)
	})})
	quotes.Clock = func() time.Time { return now }
	history := market.NewHistory(quotes, db)
	a := history.Read(context.Background(), now, true)
	if a.Warning == "" || *a.Days["2000-01-03"].Close != 100 {
		t.Fatal(a)
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM signal_daily").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err := db.Exec("DROP TRIGGER reject_vix"); err != nil {
		t.Fatal(err)
	}
	now = a.Next
	if b := history.Read(context.Background(), now, true); b.Warning != "" {
		t.Fatal(b)
	}
	if err := db.QueryRow("SELECT COUNT(*) FROM signal_daily").Scan(&n); err != nil || n != 2 {
		t.Fatal(n, err)
	}
}
