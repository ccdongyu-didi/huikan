package workbench

import (
	"bytes"
	"embed"
	"net/http"
	"text/template"
	"time"
)

// Sign-in, workspace and administration share the shell without making
// protected assets available on the public page.
//
//go:embed web/index.html web/pmcc.html web/auth.html web/admin.html web/shell.html web/shell.css web/auth.css
var pageSources embed.FS

var pages = template.Must(template.ParseFS(pageSources, "web/*"))
var authHTML = renderPage("auth.html", nil)
var adminHTML = renderPage("admin.html", nil)
var indexHTML = renderIndex(false)
var pmccHTML = renderIndex(true)

type indexOptions struct {
	PMCC, Member, Demo, Guest bool
	Scope                     string
}

func (o indexOptions) ReviewGroups() bool {
	return !o.Guest && !o.Demo && reviewGroupsEnabled()
}

func renderIndex(enabled bool) []byte {
	return renderWorkspace(indexOptions{PMCC: enabled})
}
func renderWorkspace(options indexOptions) []byte {
	return renderPage("index.html", options)
}

func renderPage(name string, options any) []byte {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, options); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

//go:embed web/guest-usage.js
var guestUsageJS []byte

//go:embed web/admin.js
var adminJS []byte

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

//go:embed web/flex.js
var flexJS []byte

//go:embed web/rewind.css
var rewindCSS []byte

//go:embed web/replay.js
var replayJS []byte

//go:embed web/review-groups.css
var reviewGroupsCSS []byte

//go:embed web/review-groups.js
var reviewGroupsJS []byte

//go:embed web/trade-units.js
var tradeUnitsJS []byte

//go:embed web/journal.js
var journalJS []byte

//go:embed web/app.js
var appJS []byte

//go:embed web/signal-paths.js
var signalPathsJS []byte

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

//go:embed web/overview.js
var overviewJS []byte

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
	case "/assets/admin.js", "/assets/usage.js", "/assets/usage.css":
		u, ok := r.Context().Value(workspaceIdentity{}).(identity)
		if !ok || !u.Admin {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/assets/admin.js":
			name, contentType, content = "admin.js", "text/javascript; charset=utf-8", adminJS
		case "/assets/usage.js":
			name, contentType, content = "usage.js", "text/javascript; charset=utf-8", usageJS
		case "/assets/usage.css":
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
	case "/assets/flex.js":
		if u, ok := r.Context().Value(workspaceIdentity{}).(identity); ok && (u.Demo || u.Guest) {
			http.NotFound(w, r)
			return
		}
		name, contentType, content = "flex.js", "text/javascript; charset=utf-8", flexJS
	case "/assets/rewind.css":
		name, contentType, content = "rewind.css", "text/css; charset=utf-8", rewindCSS
	case "/assets/replay.js":
		name, contentType, content = "replay.js", "text/javascript; charset=utf-8", replayJS
	case "/assets/review-groups.js", "/assets/review-groups.css", "/assets/trade-units.js":
		u, _ := r.Context().Value(workspaceIdentity{}).(identity)
		if !reviewGroupsEnabled() || u.Guest || u.Demo {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/assets/trade-units.js" {
			name, contentType, content = "trade-units.js", "text/javascript; charset=utf-8", tradeUnitsJS
		} else if r.URL.Path == "/assets/review-groups.js" {
			name, contentType, content = "review-groups.js", "text/javascript; charset=utf-8", reviewGroupsJS
		} else {
			name, contentType, content = "review-groups.css", "text/css; charset=utf-8", reviewGroupsCSS
		}
	case "/assets/journal.js":
		name, contentType, content = "journal.js", "text/javascript; charset=utf-8", journalJS
	case "/assets/app.js":
		name, contentType, content = "app.js", "text/javascript; charset=utf-8", appJS
	case "/assets/signal-paths.js":
		name, contentType, content = "signal-paths.js", "text/javascript; charset=utf-8", signalPathsJS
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
	case "/assets/overview.js":
		name, contentType, content = "overview.js", "text/javascript; charset=utf-8", overviewJS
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
