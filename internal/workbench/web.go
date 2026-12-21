package workbench

import (
	"bytes"
	_ "embed"
	"net/http"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

//go:embed web/app.css
var appCSS []byte

//go:embed web/agent.js
var agentJS []byte

//go:embed web/positions.js
var positionsJS []byte

//go:embed web/app.js
var appJS []byte

//go:embed web/leaps.js
var leapsJS []byte

//go:embed web/sizing.js
var sizingJS []byte

//go:embed web/budget.js
var budgetJS []byte

//go:embed web/risk.js
var riskJS []byte

//go:embed web/pmcc-scenario.js
var pmccScenarioJS []byte

func serveApp(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w, http.MethodGet, http.MethodHead)
		return
	}
	var name, contentType string
	var content []byte
	switch r.URL.Path {
	case "/", "/index.html":
		name, contentType, content = "index.html", "text/html; charset=utf-8", indexHTML
	case "/assets/app.css":
		name, contentType, content = "app.css", "text/css; charset=utf-8", appCSS
	case "/assets/agent.js":
		name, contentType, content = "agent.js", "text/javascript; charset=utf-8", agentJS
	case "/assets/positions.js":
		name, contentType, content = "positions.js", "text/javascript; charset=utf-8", positionsJS
	case "/assets/app.js":
		name, contentType, content = "app.js", "text/javascript; charset=utf-8", appJS
	case "/assets/leaps.js":
		name, contentType, content = "leaps.js", "text/javascript; charset=utf-8", leapsJS
	case "/assets/sizing.js":
		name, contentType, content = "sizing.js", "text/javascript; charset=utf-8", sizingJS
	case "/assets/budget.js":
		name, contentType, content = "budget.js", "text/javascript; charset=utf-8", budgetJS
	case "/assets/risk.js":
		name, contentType, content = "risk.js", "text/javascript; charset=utf-8", riskJS
	case "/assets/pmcc-scenario.js":
		name, contentType, content = "pmcc-scenario.js", "text/javascript; charset=utf-8", pmccScenarioJS
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
}
