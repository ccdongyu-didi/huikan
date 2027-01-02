package workbench

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedPageAndAssets(t *testing.T) {
	t.Setenv("HUIKAN_PMCC", "1")
	page := httptest.NewRecorder()
	serveApp(page, httptest.NewRequest(http.MethodGet, "/", nil))
	html := page.Body.String()
	if strings.Index(html, "/assets/charts.js") >= strings.Index(html, "/assets/overview.js") ||
		strings.Index(html, "/assets/overview.js") >= strings.Index(html, "/assets/app.js") {
		t.Fatal("load charts.js, overview.js and app.js in dependency order")
	}
	for _, asset := range []struct {
		path string
		mime string
	}{
		{"/assets/app.css", "text/css"},
		{"/assets/app.js", "text/javascript"},
		{"/assets/rewind.css", "text/css"},
		{"/assets/journal.js", "text/javascript"},
		{"/assets/review-groups.css", "text/css"},
		{"/assets/review-groups.js", "text/javascript"},
		{"/assets/trade-units.js", "text/javascript"},
		{"/assets/replay.js", "text/javascript"},
		{"/assets/flex.js", "text/javascript"},
		{"/assets/markdown-it.min.js", "text/javascript"},
		{"/assets/agent.js", "text/javascript"},
		{"/assets/leaps.js", "text/javascript"},
		{"/assets/signal-paths.js", "text/javascript"},
		{"/assets/pmcc.css", "text/css"},
		{"/assets/charts.js", "text/javascript"},
		{"/assets/overview.js", "text/javascript"},
		{"/assets/page.js", "text/javascript"},
		{"/assets/pmcc.js", "text/javascript"},
		{"/assets/pmcc-scenario.js", "text/javascript"},
	} {
		if !strings.Contains(page.Body.String(), asset.path) {
			t.Fatalf("homepage missing reference to %s", asset.path)
		}
		response := httptest.NewRecorder()
		serveApp(response, httptest.NewRequest(http.MethodGet, asset.path, nil))
		if response.Code != http.StatusOK || response.Body.Len() == 0 ||
			!strings.HasPrefix(response.Header().Get("Content-Type"), asset.mime) {
			t.Fatalf("failed to serve %s: status %d, content type %q", asset.path, response.Code, response.Header().Get("Content-Type"))
		}
	}
}

func TestWorkspaceNavigation(t *testing.T) {
	views := []string{"journal", "calendar", "spy", "overview", "trades", "leaps", "risk"}
	for name, options := range map[string]indexOptions{
		"admin":    {},
		"strategy": {PMCC: true},
		"personal": {Member: true},
		"demo":     {Member: true, Demo: true},
		"guest":    {Member: true, Demo: true, Guest: true},
	} {
		t.Run(name, func(t *testing.T) {
			page := string(renderWorkspace(options))
			_, nav, _ := strings.Cut(page, `class="workspace-nav"`)
			nav, _, _ = strings.Cut(nav, "</nav>")
			if strings.Count(nav, `data-view="`) != len(views) {
				t.Fatalf("unexpected top navigation: %s", nav)
			}
			for _, view := range views {
				token := `data-view="` + view + `"`
				var found bool
				_, nav, found = strings.Cut(nav, token)
				if !found || strings.Count(page, token) != 1 {
					t.Errorf("%s must appear once in primary navigation order", view)
				}
			}
			_, menu, hasMenu := strings.Cut(page, `id="workspace-menu"`)
			menu, _, _ = strings.Cut(menu, "</details>")
			if hasMenu == options.Guest {
				t.Errorf("menu present = %t, guest = %t", hasMenu, options.Guest)
			}
			for token, want := range map[string]bool{
				`id="menu-new-trade"`: !options.Demo,
				`data-view="import"`:  !options.Guest,
				`data-view="pmcc"`:    options.PMCC,
				`href="/admin"`:       !options.Member,
				"data-logout":         !options.Guest,
			} {
				if strings.Contains(menu, token) != want {
					t.Errorf("menu entry %s: want present = %t", token, want)
				}
			}
		})
	}
}

func TestPMCCOffline(t *testing.T) {
	t.Setenv("HUIKAN_PMCC", "")
	s := &service{}
	page := httptest.NewRecorder()
	serveApp(page, httptest.NewRequest("GET", "/", nil))
	for _, token := range []string{`data-view="pmcc"`, `id="pmcc-view"`, `id="pmcc-editor"`, "pmcc-scenario.js", "pmcc.css", "pmcc.js"} {
		if strings.Contains(page.Body.String(), token) || !strings.Contains(string(pmccHTML), token) {
			t.Error(token)
		}
	}
	if strings.Contains(s.assistant(1).Guide(), "PMCC") || !strings.Contains(page.Body.String(), `id="import-position-file"`) {
		t.Fatal("unexpected module visibility")
	}
	for _, path := range []string{"/api/pmcc", "/api/pmcc/residual", "/api/pmcc/scenario"} {
		for _, method := range []string{"GET", "POST"} {
			w := httptest.NewRecorder()
			s.handleAPI(w, httptest.NewRequest(method, path, nil))
			if w.Code != 404 {
				t.Errorf("%s %s returned %d", method, path, w.Code)
			}
		}
	}
}

func TestPMCCAssetAccess(t *testing.T) {
	for _, enabled := range []string{"", "1"} {
		t.Setenv("HUIKAN_PMCC", enabled)
		for _, admin := range []bool{false, true} {
			for _, path := range []string{"/assets/pmcc.css", "/assets/pmcc.js", "/assets/pmcc-scenario.js", "/assets/positions.js", "/assets/charts.js"} {
				req := httptest.NewRequest("GET", path, nil)
				w := httptest.NewRecorder()
				serveApp(w, req.WithContext(context.WithValue(req.Context(), workspaceIdentity{}, identity{Admin: admin})))
				want := 200
				if strings.Contains(path, "pmcc") && (!admin || enabled != "1") {
					want = 404
				}
				if w.Code != want {
					t.Errorf("%q admin=%t %s: %d", enabled, admin, path, w.Code)
				}
			}
		}
	}
}
