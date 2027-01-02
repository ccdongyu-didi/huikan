package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestPMCCBrowser(t *testing.T) {
	mockOfflineQuotes(t)
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	app, snapshot, submit := pmccPositionFixture(t)
	if w := submit("/api/pmcc/positions/import", snapshot); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	mockDaily(t, "SPY", "Nasdaq", latestCompletedSession(), 658)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := identity{ID: 1, Admin: true, Available: true}
		r = r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, u))
		switch p := r.URL.Path; {
		case p == "/api/me":
			writeJSON(w, 200, map[string]bool{"workspaceAvailable": true})
		case p == "/assets/session.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(sessionJS)
		case strings.HasPrefix(p, "/api/pmcc") || p == tradeViewPath || p == "/api/trades" || p == "/api/health":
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
