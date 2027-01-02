package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These packages read only their own tables. The valuation coordinator and
// HTTP adapters use query projections instead of reading tables themselves.
// Check SQL literals too, including Account's table-driven adjustment queries.
var readSource = regexp.MustCompile("(?i)\\b(?:from|join)\\s+(?:`?[a-z0-9_]+`?\\.)?`?([a-z0-9_]+)")

func foreignReads(owners map[string]string, path string, src []byte) ([]string, error) {
	pkg := filepath.Dir(path)
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return nil, err
	}
	var problems []string
	ast.Inspect(file, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.BinaryExpr, *ast.BasicLit:
		default:
			return true
		}
		sql, ok := sqlText(n.(ast.Expr))
		if !ok {
			return true
		}
		for _, match := range readSource.FindAllStringSubmatch(sql, -1) {
			table := strings.ToLower(match[1])
			if owner := owners[table]; owner != "" && owner != pkg {
				problems = append(problems, fset.Position(n.Pos()).String()+": "+table+" belongs to "+owner+"; use its reader or a query projection")
			}
		}
		return false
	})
	return problems, nil
}

func TestSQLReadBoundaries(t *testing.T) {
	owners := tableOwners(t)
	for _, pattern := range []string{"guestanalytics/*.go", "workbench/usage.go", "identity/*.go", "workspace/*.go", "workbench/auth.go", "workbench/member.go", "workbench/handler.go", "workbench/schedule.go", "workbench/ingestion_http.go", "app/*.go", "mysqlstore/*.go", "agent/*.go", "deepseek/*.go", "model/*.go", "workbench/agent.go", "account/*.go", "positions/*.go", "risk/*.go", "riskapp/*.go", "workbench/risk.go", "workbench/positions.go", "workbench/risk_budget.go", "workbench/stress*.go", "workbench/ibkr_drawdown.go"} {
		paths, err := filepath.Glob("../" + pattern)
		if err != nil || len(paths) == 0 {
			t.Fatal(pattern, err)
		}
		for _, path := range paths {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			problems, err := foreignReads(owners, strings.TrimPrefix(path, "../"), src)
			if err != nil {
				t.Fatal(err)
			}
			for _, problem := range problems {
				t.Error(problem)
			}
		}
	}
}

func TestForeignReadExamples(t *testing.T) {
	owners := tableOwners(t)
	for _, tc := range []struct {
		pkg, sql string
		want     int
	}{
		{"workspace", `"SELECT * FROM users"`, 1}, {"identity", `"SELECT * FROM demo_seed"`, 1}, {"agent", `"SELECT * FROM trades"`, 1}, {"deepseek", `"SELECT * FROM agent_turns"`, 1},
		{"positions", `"SELECT payload FROM pmcc_position_days"`, 0},
		{"positions", `"SELECT payload FROM ibkr_"+"trade_executions"`, 1},
		{"account", `"SELECT * FROM ibkr_daily_nav JOIN pmcc_position_days USING(account)"`, 1},
		{"risk", "\"SELECT nav FROM `ibkr_daily_nav`\"", 1},
		{"riskapp", `"SELECT 1 WHERE EXISTS(SELECT 1 FROM risk_budgets)"`, 1},
		{"workbench", `"SELECT * FROM pmcc_position_days UNION SELECT * FROM ibkr_daily_nav"`, 2},
	} {
		problems, err := foreignReads(owners, tc.pkg+"/sample.go", []byte("package sample\nconst stmt="+tc.sql))
		if err != nil || len(problems) != tc.want {
			t.Fatal(tc, problems, err)
		}
	}
}
