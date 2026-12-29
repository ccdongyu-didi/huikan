package workbench

import (
	"bytes"
	_ "embed"
	"net/http"
	"text/template"
	"time"
)

//go:embed web/index.html
var indexSource string

//go:embed web/pmcc.html
var pmccSource string

var indexTemplate = func() *template.Template {
	t := template.Must(template.New("index").Parse(indexSource))
	template.Must(t.New("pmcc").Parse(pmccSource))
	return t
}()
var indexHTML = renderIndex(false)
var pmccHTML = renderIndex(true)

type indexOptions struct {
	PMCC, Member, Demo, Guest bool
	Scope                     string
}

func renderIndex(enabled bool) []byte {
	return renderWorkspace(indexOptions{PMCC: enabled})
}
func renderWorkspace(options indexOptions) []byte {
	var buf bytes.Buffer
	if err := indexTemplate.Execute(&buf, options); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

//go:embed web/guest-usage.js
var guestUsageJS []byte

//go:embed web/usage.js
var usageJS []byte

//go:embed web/usage.css
var usageCSS []byte

//go:embed web/app.css
var appCSS []byte

//go:embed web/markdown-it.min.js
var markdownJS []byte

//go:embed web/agent.js
var agentJS []byte

//go:embed web/positions.js
var positionsJS []byte

//go:embed web/trade-chain.js
var tradeChainJS []byte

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

//go:embed web/charts.js
var chartsJS []byte

//go:embed web/page.js
var pageJS []byte

//go:embed web/pmcc.css
var pmccCSS []byte

//go:embed web/pmcc.js
var pmccJS []byte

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
		if u, ok := r.Context().Value(workspaceIdentity{}).(identity); ok {
			content = renderWorkspace(indexOptions{PMCC: u.Admin && pmccEnabled(), Member: !u.Admin, Demo: u.Demo, Guest: u.Guest, Scope: u.Scope()})
		} else if pmccEnabled() {
			content = pmccHTML
		}
	case "/assets/guest-usage.js":
		if !guestRequest(r) {
			http.NotFound(w, r)
			return
		}
		name, contentType, content = "guest-usage.js", "text/javascript; charset=utf-8", guestUsageJS
	case "/assets/usage.js", "/assets/usage.css":
		u, ok := r.Context().Value(workspaceIdentity{}).(identity)
		if !ok || !u.Admin {
			http.NotFound(w, r)
			return
		}
		name, contentType, content = "usage.js", "text/javascript; charset=utf-8", usageJS
		if r.URL.Path == "/assets/usage.css" {
			name, contentType, content = "usage.css", "text/css; charset=utf-8", usageCSS
		}
	case "/assets/app.css":
		name, contentType, content = "app.css", "text/css; charset=utf-8", appCSS
	case "/assets/markdown-it.min.js":
		name, contentType, content = "markdown-it.min.js", "text/javascript; charset=utf-8", markdownJS
	case "/assets/agent.js":
		name, contentType, content = "agent.js", "text/javascript; charset=utf-8", agentJS
	case "/assets/positions.js":
		name, contentType, content = "positions.js", "text/javascript; charset=utf-8", positionsJS
	case "/assets/trade-chain.js":
		name, contentType, content = "trade-chain.js", "text/javascript; charset=utf-8", tradeChainJS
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
	case "/assets/charts.js":
		name, contentType, content = "charts.js", "text/javascript; charset=utf-8", chartsJS
	case "/assets/page.js":
		name, contentType, content = "page.js", "text/javascript; charset=utf-8", pageJS
	case "/assets/pmcc.css", "/assets/pmcc.js", "/assets/pmcc-scenario.js":
		u, authenticated := r.Context().Value(workspaceIdentity{}).(identity)
		if !pmccEnabled() || (authenticated && !u.Admin) {
			http.NotFound(w, r)
			return
		}
		name, contentType, content = "pmcc.js", "text/javascript; charset=utf-8", pmccJS
		if r.URL.Path == "/assets/pmcc.css" {
			name, contentType, content = "pmcc.css", "text/css; charset=utf-8", pmccCSS
		} else if r.URL.Path == "/assets/pmcc-scenario.js" {
			name, content = "pmcc-scenario.js", pmccScenarioJS
		}
	default:
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
}
