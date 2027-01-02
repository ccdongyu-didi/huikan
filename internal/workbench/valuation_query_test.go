package workbench

import (
	"context"
	"testing"
	"time"

	"huikan/internal/risk"
)

func TestValuationQueries(t *testing.T) { checkValuationQueries(t, positionFixture(t)) }

func TestMySQLValuationQueries(t *testing.T) {
	db, err := disposableMySQL(t).Workspace("valuation")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := initializeReview(db); err != nil {
		t.Fatal(err)
	}
	checkValuationQueries(t, &service{db: db})
}

func checkValuationQueries(t *testing.T, s *service) {
	t.Helper()
	s.db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	const day = "2025-12-18"
	const target = "2025-12-19"
	mark := 10.
	if err := s.ingest().SavePositionReport(ctx, []pmccPositionDay{
		{Account: "A", Date: day, Positions: map[string]pmccPosition{"1": {Quantity: 1, Mark: &mark, Multiplier: 100}}},
		{Account: "B", Date: day, Positions: map[string]pmccPosition{}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	exec := func(stmt string) {
		t.Helper()
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO ibkr_daily_nav VALUES
 ('A','2025-12-18','EUR',123,'test'),('A','2025-12-19','USD',8000,'test'),
 ('B','2025-12-18','USD',777,'test')`)
	// C's payload must neither override A nor break A's selected-account query.
	exec(`INSERT INTO pmcc_position_days VALUES ('C','2025-12-18','{"account":"A","date":"2025-12-18","positions":{}}')`)
	stressFill(t, s, "A", day, "1", "open", "C", "100")
	stressFill(t, s, "B", day, "1", "other", "P", "99")
	stressFill(t, s, "A", target, "1", "later", "P", "98")
	q := s.queries()
	snapshot := func(id, ccy string) risk.Stress {
		t.Helper()
		a, err := q.Snapshot(ctx, id, ccy, target, "SPY")
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	if _, err := q.Snapshot(ctx, "C", "USD", target, "SPY"); err == nil {
		t.Fatal("mismatched snapshot accepted")
	}
	exec(`UPDATE pmcc_position_days SET payload='{"account":"C","date":"2025-12-18","positions":null}' WHERE account='C'`)
	if _, err := q.Positions(ctx, "C", target); err == nil {
		t.Fatal("list accepted null positions")
	}
	if a := snapshot("C", "USD"); a.Date != day || len(a.Contracts) != 0 || a.Message == "" {
		t.Fatal(a)
	}
	exec(`UPDATE pmcc_position_days SET payload='invalid' WHERE account='C'`)
	a := snapshot("A", "USD")
	if a.Date != day || a.Target != target || a.NAV != nil || len(a.Contracts) != 1 || a.Contracts[0].Reason != "" || a.Contracts[0].Strike != 100 || a.Contracts[0].Quantity != 1 {
		t.Fatalf("wrong snapshot: %+v", a)
	}
	report, err := q.Positions(ctx, "A", target)
	if err != nil || report.Date != day || len(report.Rows) != 1 || report.Rows[0].Strike != 100 || report.Rows[0].PutCall != "C" {
		t.Fatal(report, err)
	}
	empty, missing := snapshot("B", "USD"), snapshot("D", "USD")
	if empty.Date != day || empty.NAV == nil || *empty.NAV != 777 || len(empty.Contracts) != 0 || missing.Date != "" || missing.NAV != nil || empty.Message == missing.Message {
		t.Fatal(empty, missing)
	}
	exec(`INSERT INTO ibkr_daily_nav VALUES ('A','2025-12-18','USD',0,'test')`)
	if a := snapshot("A", "USD"); a.NAV == nil || *a.NAV != 0 || snapshot("A", "EUR").NAV != nil {
		t.Fatal(a)
	}
	exec(`UPDATE ibkr_daily_nav SET nav=10000 WHERE account='A' AND currency='USD' AND report_date='2025-12-18'`)
	if err := risk.SetFloor(ctx, s.db, "A", "0", false); err != nil {
		t.Fatal(err)
	}
	app := s.valuation()
	calls := 0
	app.Close = func(ctx, network context.Context, symbol, date string) (risk.Quote, error) {
		calls++
		if symbol != "SPY" || date != day || s.db.Stats().InUse != 0 {
			t.Fatalf("quote scope %s %s, pool: %+v", symbol, date, s.db.Stats())
		}
		if err := s.db.PingContext(ctx); err != nil {
			t.Fatal(err)
		}
		return risk.Quote{Price: 100, Source: "fixture"}, nil
	}
	b, err := app.Budget(ctx, "A", target)
	if err != nil || b.Date != target || b.Target != target || b.NAV == nil || *b.NAV != 8000 || b.Floor == nil || *b.Floor != 0 || b.Stress == nil || b.Stress.Target != target || b.Fallback == nil || b.Fallback.Date != day || !b.Fallback.CompleteBudget() || *b.Fallback.NAV != 10000 {
		t.Fatal(b, err)
	}
	stress, err := app.Stress(ctx, "A", "USD", target, "SPY", .1, false, risk.Grid{})
	if err != nil || stress.Target != target || stress.Date != day || stress.FallbackReason == "" || stress.Source != "fixture" || stress.Covered != 1 || calls != 2 {
		t.Fatal(stress, err, calls)
	}
}
