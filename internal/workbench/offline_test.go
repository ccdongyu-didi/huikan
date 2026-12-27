package workbench

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestResearchOffline(t *testing.T) {
	t.Setenv("HUIKAN_RESEARCH", "1")
	s := &service{}
	if strings.Contains(string(indexHTML), "research") || strings.Contains(string(appJS), "createResearchPage") {
		t.Fatal("research UI still linked")
	}
	for _, path := range []string{"/api/research/tasks", "/api/research/preview", "/assets/research.js"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "/preview") {
			method = http.MethodPost
		}
		r := httptest.NewRequest(method, path, nil)
		w := httptest.NewRecorder()
		if strings.HasPrefix(path, "/api/") {
			s.handleAPI(w, r)
		} else {
			serveApp(w, r)
		}
		if w.Code != http.StatusNotFound {
			t.Errorf("%s returned %d", path, w.Code)
		}
	}
}
