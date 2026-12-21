package workbench

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestEmbeddedPageAndAssets(t *testing.T) {
	page := httptest.NewRecorder()
	serveApp(page, httptest.NewRequest(http.MethodGet, "/", nil))
	for _, asset := range []struct {
		path string
		mime string
	}{
		{"/assets/app.css", "text/css"},
		{"/assets/app.js", "text/javascript"},
		{"/assets/agent.js", "text/javascript"},
		{"/assets/leaps.js", "text/javascript"},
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
