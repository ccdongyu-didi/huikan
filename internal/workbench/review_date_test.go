package workbench

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManualNewYorkDate(t *testing.T) {
	for _, zone := range []string{"America/Los_Angeles", "Asia/Shanghai", "America/New_York"} {
		loc, err := time.LoadLocation(zone)
		if err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct{ at, day, next string }{
			{"2026-12-16T05:30:00Z", "2026-12-16", "2026-12-17"},
			{"2026-12-31T17:00:00Z", "2026-12-31", "2027-01-01"},
			{"2026-07-01T03:59:59Z", "2026-06-30", "2026-07-01"},
			{"2026-07-01T04:00:00Z", "2026-07-01", "2026-07-02"},
		} {
			t.Run(zone+"/"+tc.day, func(t *testing.T) {
				db, err := openDatabase(filepath.Join(t.TempDir(), "day.db"))
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				at, _ := time.Parse(time.RFC3339, tc.at)
				s := &service{db: db, now: func() time.Time { return at.In(loc) }}
				item := trade{ID: "d", Asset: "SPY", Side: "long", OptionType: "call", Strike: 500, Expiration: "2027-01-15", Entry: 1, Exit: 2, Quantity: 1, Multiplier: 100}
				for _, c := range []struct {
					method, path, date string
					status             int
				}{
					{"POST", "/api/trades", tc.next, 400}, {"POST", "/api/trades", tc.day, 201},
					{"PUT", "/api/trades/d", tc.next, 400}, {"PUT", "/api/trades/d", tc.day, 200},
				} {
					item.Date = c.date
					b, _ := json.Marshal(item)
					w := serveTradeClient(t, s, c.method, c.path, string(b))
					if w.Code != c.status || c.status == 400 && !strings.Contains(w.Body.String(), "美东今天 "+tc.day) {
						t.Fatal(w.Code, w.Body.String())
					}
				}
			})
		}
	}
}

func TestReviewDateBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("requires Playwright")
	}
	db, err := openDatabase(filepath.Join(t.TempDir(), "calendar.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	srv := chartBrowserServer(&service{db: db, now: func() time.Time { return time.Date(2026, 12, 31, 17, 0, 0, 0, time.UTC) }})
	defer srv.Close()
	if out, err := exec.Command(node, "review-date.browser.cjs", srv.URL).CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
}
