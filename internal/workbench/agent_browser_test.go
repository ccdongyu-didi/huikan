package workbench

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"huikan/internal/ledger"
)

// Optional browser smoke test. Only the temporary database and synthetic trades are served.
func TestAgentBrowser(t *testing.T) {
	node := os.Getenv("HUIKAN_AGENT_TEST_NODE")
	if node == "" {
		t.Skip("set HUIKAN_AGENT_TEST_NODE and NODE_PATH for Playwright")
	}
	t.Setenv("HUIKAN_PMCC", "")
	t.Setenv("DEEPSEEK_API_KEY", "test")
	old := deepSeekClient
	defer func() { deepSeekClient = old }()
	deepSeekClient = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		stream := deepSeekTestEvents(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"a","type":"function","function":{"name":"workbench","arguments":"{\"action\":\"suggest\",\"suggestion\":\"观察追涨\"}"}}]},"finish_reason":"tool_calls"}]}`)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(stream))}, nil
	})}
	path := filepath.Join(t.TempDir(), "demo.db")
	for i := 0; i < 2; i++ {
		db, err := openDatabase(path)
		if err != nil {
			t.Fatal(err)
		}
		s := service{db: db}
		if i == 0 {
			seedAgent(t, &s)
			if _, err := db.Exec("UPDATE trades SET asset='AAPL',exit=2.5 WHERE id='demo-01'; UPDATE trades SET asset='MSFT',exit=1.5 WHERE id='demo-02'; UPDATE trades SET asset='QQQ',exit=2.2 WHERE id='demo-03'; UPDATE trades SET exit=1.8 WHERE id='demo-04'"); err != nil {
				t.Fatal(err)
			}
			for i, day := range []string{"2025-10-28", "2025-10-29"} {
				item := trade{ID: fmt.Sprint("short-", i), Asset: "SPY", Market: "美股期权", OptionType: "put", Side: "short", OpenDate: day, Date: "2025-10-31", Expiration: "2025-12-31", Strike: 490, Entry: 5, Exit: 1, Quantity: 1, Multiplier: 100, IBKRCloseID: "short-close", IBKROpenID: day}
				if _, e := ledger.Insert(context.Background(), db, item); e != nil {
					t.Fatal(e)
				}
			}
		}
		server := chartBrowserServer(&s)
		cmd := exec.Command(node, "agent.browser.cjs", server.URL, fmt.Sprint(i))
		output, err := cmd.CombinedOutput()
		server.Close()
		db.Close()
		t.Log(string(output))
		if err != nil {
			t.Fatal(err)
		}
	}
}

func chartBrowserServer(s *service, extraAPIs ...string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := identity{ID: 1, Admin: true, Available: true}
		r = r.WithContext(context.WithValue(r.Context(), workspaceIdentity{}, u))
		switch r.URL.Path {
		case "/api/me":
			writeJSON(w, 200, map[string]bool{"workspaceAvailable": true})
		case "/assets/session.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Write(sessionJS)
		case tradeViewPath, "/api/health", "/api/trades", "/api/trade-chain", "/api/agent":
			s.handleAPI(w, r.WithContext(context.WithValue(r.Context(), sessionUserKey{}, int64(1))))
		default:
			if strings.HasPrefix(r.URL.Path, "/api/trades/") || slices.Contains(extraAPIs, r.URL.Path) {
				s.handleAPI(w, r)
				return
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				writeJSON(w, 200, []string{})
				return
			}
			serveApp(w, r)
		}
	}))
}
