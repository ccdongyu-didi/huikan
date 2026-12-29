package architecture

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Every production package under internal must declare its direct dependencies.
// Checking every edge also prevents an unregistered intermediary bypassing the policy.
var allowed = map[string][]string{
	"app":        {"identity", "migration", "mysqlstore", "workbench"},
	"mysqlstore": {}, "migration": {"mysqlstore", "workspace"},
	"guestanalytics": {},
	"workbench":      {"guestanalytics", "account", "agent", "calendar", "deepseek", "httpx", "identity", "ingestion", "ledger", "market", "optionpricing", "positions", "query", "review", "risk", "riskapp", "strategy/leaps", "tradeapp", "workspace"},
	"workspace":      {"identity", "account", "ledger", "calendar", "positions", "risk"},
	"identity":       {}, "ledger": {}, "review": {}, "positions": {},
	"agent": {"calendar", "ledger", "market", "model", "positions", "query"},
	"model": {}, "deepseek": {"model"},
	"calendar": {}, "market": {"calendar", "httpx"}, "optionpricing": {},
	"account": {"calendar"}, "risk": {"account", "calendar", "optionpricing", "positions"},
	"tradeapp": {"ledger", "review"},
	"riskapp":  {"query", "risk"},
	"query":    {"calendar", "account", "ledger", "risk", "positions"},
	"httpx":    {}, "strategy/leaps": {"calendar", "market"},
	"ingestion": {"account", "calendar", "httpx", "ledger", "positions"},
}

func permitted(from, to string) bool {
	return slices.Contains(allowed[from], to)
}

func permittedImport(from, dep string) bool {
	if to, ok := strings.CutPrefix(dep, "huikan/internal/"); ok {
		return permitted(from, to)
	}
	switch dep {
	case "github.com/go-sql-driver/mysql":
		return from == "mysqlstore"
	case "modernc.org/sqlite":
		return from == "migration"
	case "net", "net/http", "net/rpc", "net/smtp", "net/http/httputil":
		switch from {
		case "guestanalytics", "account", "calendar", "ledger", "optionpricing", "positions", "query", "review", "risk", "riskapp", "tradeapp", "workspace":
			return false
		}
	}
	return true
}

func TestDomainDependencies(t *testing.T) {
	const prefix = "huikan/internal/"
	cmd := exec.Command("go", "list", "-f", "{{.ImportPath}} {{join .Imports \" \"}}", "../...")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %s: %v", out, err)
	}
	seen := map[string]bool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], prefix) {
			continue
		}
		from := strings.TrimPrefix(fields[0], prefix)
		if from == "architecture" {
			continue
		}
		seen[from] = true
		if _, ok := allowed[from]; !ok {
			t.Errorf("undeclared domain %s", from)
		}
		for _, dep := range fields[1:] {
			if !permittedImport(from, dep) {
				t.Errorf("forbidden dependency: %s -> %s", from, dep)
			}
		}
	}
	for pkg := range allowed {
		if !seen[pkg] {
			t.Errorf("missing domain %s", pkg)
		}
	}
}

func TestForbiddenEdges(t *testing.T) {
	for _, edge := range [][2]string{
		{"workbench", "mysqlstore"}, {"workbench", "migration"}, {"workbench", "app"}, {"mysqlstore", "workbench"}, {"ingestion", "app"}, {"httpx", "workbench"}, {"query", "mysqlstore"},
		{"identity", "workspace"}, {"identity", "workbench"}, {"workspace", "workbench"}, {"workspace", "ingestion"},
		{"agent", "deepseek"}, {"agent", "workbench"}, {"agent", "ingestion"}, {"deepseek", "query"}, {"deepseek", "agent"}, {"model", "agent"},
		{"positions", "ingestion"}, {"positions", "account"}, {"risk", "market"}, {"riskapp", "workbench"}, {"query", "riskapp"},
		{"market", "strategy/leaps"}, {"market", "risk"}, {"market", "workbench"}, {"ledger", "review"}, {"review", "ledger"}, {"tradeapp", "workbench"},
		{"positions", "strategy/leaps"}, {"calendar", "workbench"},
		{"risk", "query"}, {"query", "workbench"}, {"query", "ingestion"}, {"risk", "agent"}, {"account", "risk"},
	} {
		if permitted(edge[0], edge[1]) {
			t.Errorf("unexpected permission: %s -> %s", edge[0], edge[1])
		}
	}
}

func TestForbiddenInfrastructureImports(t *testing.T) {
	for _, tc := range [][2]string{{"workbench", "github.com/go-sql-driver/mysql"}, {"workbench", "modernc.org/sqlite"}, {"risk", "net/http"}, {"optionpricing", "net"}, {"query", "huikan/internal/mysqlstore"}, {"httpx", "huikan/internal/app"}} {
		if permittedImport(tc[0], tc[1]) {
			t.Errorf("unexpected permission: %s -> %s", tc[0], tc[1])
		}
	}
}
