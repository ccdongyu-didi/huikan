package ingestion

import (
	"errors"
	"testing"
	"time"

	"huikan/internal/calendar"
)

func TestScheduledWindow(t *testing.T) {
	for _, c := range []struct{ utc, key, target string }{
		{"2026-07-15T05:30:00Z", "2026-07-15/01:30", "2026-07-14"},
		{"2026-12-16T06:30:00Z", "2026-12-16/01:30", "2026-12-15"},
		{"2026-11-01T05:30:00Z", "2026-11-01/01:30", "2026-10-30"},
		{"2026-11-01T06:30:00Z", "2026-11-01/01:30", "2026-10-30"},
		{"2026-11-28T06:30:00Z", "2026-11-28/01:30", "2026-11-27"},
		{"2027-01-01T05:55:00Z", "2026-12-31/08:30", "2026-12-30"},
		{"2027-01-01T06:30:00Z", "2027-01-01/01:30", "2026-12-31"},
		{"2027-01-02T08:30:00Z", "2027-01-02/03:30", "2026-12-31"},
	} {
		now, err := time.Parse(time.RFC3339, c.utc)
		if err != nil {
			t.Fatal(err)
		}
		w := windowAt(now)
		if w.Key != c.key || w.Target != c.target || !w.Next.After(now) {
			t.Fatalf("%s %+v", c.utc, w)
		}
	}
}

func TestScheduledLongOutage(t *testing.T) {
	at := time.Date(2027, 1, 1, 1, 30, 0, 0, calendar.NewYork())
	start := at.AddDate(-2, 0, 0)
	win := windowAt(at)
	for _, kind := range flexKinds {
		w := scheduleWork{Days: map[string]*dueDay{}, Registered: "2024-12-31", Through: "2024-12-31"}
		w.register(kind, reportProof{}, start, win)
		want := len(calendar.Sessions("2025-01-01", "2026-12-31"))
		if kind == "cash" || kind == "trades" {
			want = 730
		}
		if len(w.Days) != want || w.Days["2025-01-02"] == nil {
			t.Fatalf("%s missing dates %d/%d", kind, len(w.Days), want)
		}
		w.register(kind, reportProof{}, start, win)
		if len(w.Days) != want {
			t.Fatal("duplicate registration")
		}
		r, _ := w.choose(kind, false, at, win)
		if r.To != win.Target || r.From < shiftDay(r.To, -364) {
			t.Fatal(r)
		}
		if kind == "positions" && r.From != r.To {
			t.Fatal("ranged positions")
		}
		if n := len(datesFor(kind, weekStart(kind, win.Target), win.Target)); kind == "positions" && n != 30 || kind == "cash" && n != 30 {
			t.Fatal(n)
		}
	}
}

func TestScheduledRetryClassification(t *testing.T) {
	for code, want := range map[int]string{1003: waitingReport, 1004: waitingReport, 1005: waitingReport, 1006: waitingReport, 1007: waitingReport, 1008: waitingReport, 1019: waitingReport, 1018: waitingRate, 429: waitingRate, 1012: invalidToken, 1015: invalidToken, 1014: invalidQuery} {
		if got := classifyFlex(flexError(code)); got != want {
			t.Fatal(code, got)
		}
	}
	if classifyFlex(errors.New("transport")) != waitingNet {
		t.Fatal("transport")
	}
	p := requestPacer{recent: map[[32]byte][]time.Time{}}
	at := time.Now()
	var key [32]byte
	for i := 0; i < 10; i++ {
		when := at.Add(time.Duration(i) * time.Second)
		if p.reserve(key, when) != 0 || p.reserve(key, when) == 0 {
			t.Fatal("second", i)
		}
	}
	if p.reserve(key, at.Add(10*time.Second)) != 50*time.Second || p.reserve(key, at.Add(time.Minute)) != 0 {
		t.Fatal("minute")
	}
}

func TestScheduledDelayedFirstWindow(t *testing.T) {
	now := time.Date(2026, 12, 20, 3, 30, 0, 0, calendar.NewYork()) // Sunday after a Friday close.
	win := windowAt(now)
	proof := reportProof{Periods: [][]calendar.Range{{{From: "2026-12-16", To: "2026-12-17"}}}}
	for _, kind := range flexKinds {
		w := scheduleWork{Days: map[string]*dueDay{}}
		w.register(kind, proof, now, win)
		batch, _ := w.choose(kind, false, now, win)
		if kind == "positions" {
			if batch.To != "2026-12-18" || batch.From != batch.To {
				t.Fatal(batch)
			}
			continue
		}
		if batch.To != "2026-12-19" || batch.From != "2026-12-16" || w.ReviewFrom != "2026-12-11" {
			t.Fatal(kind, batch, w)
		}
		if kind == "nav" && w.Target != "2026-12-18" {
			t.Fatal(w.Target)
		}
		monday := now.AddDate(0, 0, 1)
		w.register(kind, proof, now, windowAt(monday))
		retry, _ := w.choose(kind, false, monday, windowAt(monday))
		if retry != batch {
			t.Fatal("changed the retry cutoff", retry, batch)
		}
	}
}

func TestScheduledRetainsOldGap(t *testing.T) {
	at := time.Date(2027, 1, 3, 5, 30, 0, 0, calendar.NewYork())
	win := windowAt(at)
	w := scheduleWork{Registered: "2026-12-31", Target: "2026-12-31", Week: "2026-12-27", Days: map[string]*dueDay{"2026-11-16": {Days: 4, Next: at.Unix()}}}
	w.register("positions", reportProof{}, at.AddDate(0, -3, 0), win)
	r, _ := w.choose("positions", true, at, win)
	if r.From != "2026-11-16" || r.From != r.To {
		t.Fatal(r)
	}
	n := len(w.Days)
	w.register("positions", reportProof{}, at.AddDate(0, -3, 0), win)
	if len(w.Days) != n || n != 31 {
		t.Fatal(n, len(w.Days))
	}
}
