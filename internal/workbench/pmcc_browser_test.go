package workbench

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"huikan/internal/market"
)

func TestPMCCBrowser(t *testing.T) {
	mockQuotes(t, snapshotHTTP)
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	app, snapshot, submit := pmccPositionFixture(t)
	if w := submit("/api/pmcc/positions/import", snapshot); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	now := time.Now().UTC()
	target := latestCompletedSession()
	date, _ := time.Parse(time.DateOnly, target)
	key := market.NewRange("SPY", date.AddDate(0, -1, 0).Format(time.DateOnly), target)
	if recent := market.RecentSPY(now); recent.To == target {
		key = recent
	}
	quotes.Primary.Store(key, []spyCandle{{Date: target, Close: 658}}, now)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/api/me":
			writeJSON(w, 200, map[string]bool{"workspaceAvailable": true})
		case p == "/assets/session.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(sessionJS)
		case strings.HasPrefix(p, "/api/pmcc") || p == "/api/trades" || p == "/api/health":
			app.handleAPI(w, r)
		case strings.HasPrefix(p, "/api/"):
			writeJSON(w, 200, []string{})
		default:
			serveApp(w, r)
		}
	}))
	defer server.Close()
	if out, err := exec.Command(node, "pmcc.browser.cjs", server.URL).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
}
