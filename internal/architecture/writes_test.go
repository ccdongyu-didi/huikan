package architecture

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Each entry is a single existing write site, consumed once. Remove it when
// the owning package takes over. No workbench-wide exemption.
func legacyWrites() map[string]bool {
	sites := map[string]bool{}
	add := func(file, fn string, operations ...string) {
		for _, op := range operations {
			sites["workbench/"+file+".go:"+fn+" "+op] = true
		}
	}
	// PMCC (batch 4).
	add("pmcc", "savePMCCStrategy", "insert pmcc_strategies", "update pmcc_strategies", "insert pmcc_strategy_legs", "delete pmcc_strategy_legs")
	return sites
}

// Dynamic SQL needs explicit review. Match the file, enclosing function,
// method and argument expression. Reusing an exception fails the test.
func dynamicSites() map[string]int {
	return map[string]int{
		// Only the count of bound 5-column tuples varies, never a name or value.
		`market/history_store.go:save ExecContext insert+strings.Repeat(",(?,?,?,?,?)", n-1)+upsert`:                                                                  1,
		"account/store.go:ReadAdjustedNAVTx QueryContext read.query":                                                                                                  1,
		`ingestion/review_dates.go:readReviewDates QueryContext prefix+strings.Repeat(",?", len(ids)-1)+")"`:                                                          1,
		"ingestion/evidence.go:ReadIBKRCoverage QueryContext source.query":                                                                                            1,
		`query/review.go:ReviewClosings QueryContext "SELECT id,ibkr_close_id FROM trades WHERE id IN "+placeholders(n)`:                                              1,
		`query/review.go:readReviewLots QueryContext fields+key+placeholders(len(ids))+" ORDER BY t.id"`:                                                              1,
		"query/closings.go:readClosings QueryContext columns+source+order":                                                                                            1,
		"mysqlstore/mysql.go:install Exec statement":                                                                                                                  1,
		"mysqlstore/mysql.go:prepare Exec \"CREATE DATABASE IF NOT EXISTS `\" + name + \"` CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_bin\"":                          1,
		`migration/migrate.go:copyTo QueryRow "SELECT COUNT(*) FROM " + dst`:                                                                                          2,
		"migration/migrate.go:copyRows Query \"SELECT * FROM `\" + table + \"` ORDER BY rowid\"":                                                                      1,
		`migration/migrate.go:copyRows Prepare "INSERT INTO " + dst + " (" + strings.Join(columns, ",") + ") VALUES (" + strings.Repeat("?,", len(columns)-1) + "?)"`: 1,
	}
}

// Recognize only the single-table forms used here. Reject ambiguous syntax,
// DDL, multiple statements and qualified tables rather than guessing an owner.
var (
	sqlRead   = regexp.MustCompile(`^select\b`)
	sqlInsert = regexp.MustCompile("^(insert|replace)(?: +ignore)? +(?:into +)?`?([a-z_0-9]+)`?(?: *\\(| +(?:values?|set|select)\\b)")
	sqlUpdate = regexp.MustCompile("^update +`?([a-z_0-9]+)`? +set\\b")
	sqlDelete = regexp.MustCompile("^delete +from +`?([a-z_0-9]+)`?(?: +where\\b|$)")
)

func writeTarget(sql string) (op, table string) {
	s := strings.ToLower(strings.Join(strings.Fields(sql), " "))
	s = strings.TrimSuffix(s, ";")
	if !strings.Contains(s, ";") && !strings.Contains(s, "/*!") {
		if sqlRead.MatchString(s) {
			return "", ""
		}
		if m := sqlInsert.FindStringSubmatch(s); m != nil {
			return m[1], m[2]
		}
		if m := sqlUpdate.FindStringSubmatch(s); m != nil {
			return "update", m[1]
		}
		if m := sqlDelete.FindStringSubmatch(s); m != nil {
			return "delete", m[1]
		}
	}
	return "unsupported", ""
}

// Resolve literals, same-file named constants and concatenations, including
// backtick-quoted column names embedded inside raw Go strings.
func sqlText(e ast.Expr) (string, bool) {
	switch x := ast.Unparen(e).(type) {
	case *ast.BasicLit:
		if x.Kind == token.STRING {
			v, err := strconv.Unquote(x.Value)
			return v, err == nil
		}
	case *ast.BinaryExpr:
		if x.Op == token.ADD {
			a, ok := sqlText(x.X)
			b, ok2 := sqlText(x.Y)
			return a + b, ok && ok2
		}
	case *ast.Ident:
		if x.Obj != nil && x.Obj.Kind == ast.Con {
			spec := x.Obj.Decl.(*ast.ValueSpec)
			for i, n := range spec.Names {
				if n.Name == x.Name && i < len(spec.Values) {
					return sqlText(spec.Values[i])
				}
			}
		}
	}
	return "", false
}

// SQL in a prepared statement is inspected at Prepare, not when binding values.
func prepared(e ast.Expr) bool {
	id, ok := e.(*ast.Ident)
	if !ok || id.Obj == nil {
		return false
	}
	decl, ok := id.Obj.Decl.(*ast.AssignStmt)
	if !ok || len(decl.Rhs) != 1 || decl.Lhs[0].Pos() != id.Obj.Pos() {
		return false
	}
	call, ok := decl.Rhs[0].(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "Prepare" || sel.Sel.Name == "PrepareContext")
}

type writePolicy struct {
	owners  map[string]string
	legacy  map[string]bool
	dynamic map[string]int
}

func (p writePolicy) inspect(path string, src []byte) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, src, 0)
	if err != nil {
		return []string{err.Error()}
	}
	var problems []string
	for _, decl := range file.Decls {
		fn := "<init>"
		if d, ok := decl.(*ast.FuncDecl); ok {
			fn = d.Name.Name
		}
		site := path + ":" + fn
		ast.Inspect(decl, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			method := sel.Sel.Name
			arg := 0
			switch method {
			case "Exec", "Prepare", "Query", "QueryRow":
			case "ExecContext", "PrepareContext", "QueryContext", "QueryRowContext":
				arg = 1
			default:
				return true
			}
			if len(call.Args) <= arg || prepared(sel.X) {
				return true
			}
			expr := call.Args[arg]
			pos := fset.Position(expr.Pos())
			report := func(reason string) { problems = append(problems, fmt.Sprintf("%s (%s): %s", pos, fn, reason)) }
			sql, static := sqlText(expr)
			if !static {
				key := site + " " + method + " " + string(src[pos.Offset:fset.Position(expr.End()).Offset])
				if p.dynamic[key] > 0 {
					p.dynamic[key]--
				} else {
					report("unreviewed dynamic SQL: " + key)
				}
				return true
			}
			if site == "migration/migrate.go:Copy" && sql == "SET SESSION sql_mode=CONCAT_WS(',',@@SESSION.sql_mode,'NO_AUTO_VALUE_ON_ZERO','STRICT_ALL_TABLES')" {
				return true
			}
			// The two in-place index upgrades have no data-writing privileges.
			if site == "mysqlstore/mysql.go:ensureTradeIndexes" && method == "Exec" && (sql == "CREATE INDEX trades_review_date ON trades (trade_date,ibkr_close_id)" || sql == "CREATE INDEX trades_review_closing ON trades (ibkr_close_id)") {
				return true
			}
			op, table := writeTarget(sql)
			if op == "" {
				return true
			}
			if op == "unsupported" {
				report("unsupported SQL or DDL: " + sql)
				return true
			}
			key := site + " " + op + " " + table
			if p.legacy[key] {
				delete(p.legacy, key)
				return true
			}
			if owner := p.owners[table]; owner == "" || owner != filepath.Dir(path) {
				report(fmt.Sprintf("%s %s: owner %q, caller %q", op, table, owner, filepath.Dir(path)))
			}
			return true
		})
	}
	return problems
}

func TestSQLWriteOwnership(t *testing.T) {
	p := writePolicy{tableOwners(t), legacyWrites(), dynamicSites()}
	check := func(path string) {
		src, err := os.ReadFile("../../" + path)
		if err != nil {
			t.Fatal(err)
		}
		for _, issue := range p.inspect(strings.TrimPrefix(path, "internal/"), src) {
			t.Error(issue)
		}
	}
	roots, err := filepath.Glob("../../*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range roots {
		if !strings.HasSuffix(path, "_test.go") {
			check(filepath.Base(path))
		}
	}
	err = fs.WalkDir(os.DirFS("../.."), "internal", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(path, ".go") && !strings.HasSuffix(path, "_test.go") {
			check(path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for key := range p.legacy {
		t.Error("remove obsolete write exception:", key)
	}
	for key, n := range p.dynamic {
		if n != 0 {
			t.Error("review obsolete dynamic exception:", key)
		}
	}
}

func TestSQLWriteBoundaries(t *testing.T) {
	owners := tableOwners(t)
	for _, tc := range []struct{ path, code, want string }{
		{"review/store.go", `tx.Exec("DELETE FROM trade_tags WHERE ref_id=?",id)`, ""},
		{"workbench/agent.go", `db.Exec("DELETE FROM agent_memories")`, "owner"},
		{"workbench/agent.go", `tx.Exec("INSERT INTO agent_turns VALUES(?,?,?)")`, "owner"},
		{"agent/store.go", `tx.Exec("INSERT INTO agent_turns VALUES(?,?,?)")`, ""},
		{"workbench/pmcc_scenario.go", `tx.PrepareContext(ctx,"INSERT INTO market_closes VALUES(?,?,?,?)")`, "owner"},
		{"workbench/leaps.go", `db.Exec("INSERT INTO leaps_daily VALUES(?,?,?)")`, "owner"},
		{"market/store.go", `db.Exec("INSERT INTO leaps_daily VALUES(?,?,?)")`, ""},
		{"query/list.go", `db.Query("SELECT * FROM trade_tags")`, ""},
		{"query/list.go", `db.Query("DELETE FROM trade_tags")`, "owner"},
		{"workbench/server.go", `tx.ExecContext(ctx,"INSERT INTO "+"trade_ratings VALUES(?,?,?)")`, "owner"},
		{"ledger/store.go", "const sql = \"UPDATE `trade_tags` SET tags_json=?\"; tx.PrepareContext(ctx,sql)", "owner"},
		{"review/store.go", `db.Prepare("REPLACE INTO trades(id) VALUES (?)")`, "owner"},
		{"review/store.go", `db.QueryRowContext(ctx,"INSERT IGNORE INTO new_table VALUES (?)")`, "owner"},
		{"review/store.go", `db.Exec("DROP TABLE trade_tags")`, "unsupported"},
		{"review/store.go", `db.Exec("UPDATE trade_tags, trades SET trades.note=?")`, "unsupported"},
		{"review/store.go", `db.Exec("UPDATE other.trade_tags SET tags_json=?")`, "unsupported"},
		{"review/store.go", `db.Exec("SELECT 1; DELETE FROM trades")`, "unsupported"},
		{"review/store.go", `db.Exec("DELETE FROM "+table)`, "dynamic"},
		{"tradeapp/commands.go", `db.Exec("INSERT INTO trades SELECT * FROM trades")`, "owner"},
		{"workbench/auth.go", `db.Exec("DELETE FROM sessions")`, "owner"},
		{"workspace/demo.go", `tx.Exec("INSERT INTO ibkr_daily_nav VALUES(?)")`, "owner"},
		{"workspace/store.go", `db.Exec("UPDATE workspaces SET demo=0")`, "owner"},
		{"workbench/member.go", `tx.Exec("INSERT INTO demo_seed VALUES(1)")`, "owner"},
	} {
		p := writePolicy{owners, legacyWrites(), dynamicSites()}
		problems := p.inspect(tc.path, []byte("package sample\nfunc write(){"+tc.code+"}"))
		if tc.want == "" && len(problems) != 0 || tc.want != "" && (len(problems) != 1 || !strings.Contains(problems[0], tc.want)) {
			t.Errorf("%s %s: want %q got %v", tc.path, tc.code, tc.want, problems)
		}
	}
	p := writePolicy{owners, legacyWrites(), dynamicSites()}
	source := []byte(`package workbench
 func savePMCCStrategy(){tx.Exec("DELETE FROM pmcc_strategy_legs")}`)
	if len(p.inspect("workbench/pmcc.go", source)) != 0 || len(p.inspect("workbench/pmcc.go", source)) != 1 {
		t.Error("legacy exception must cover exactly one write site")
	}
}
