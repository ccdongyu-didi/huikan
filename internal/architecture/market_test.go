package architecture

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// Package imports alone cannot prevent a workbench handler from introducing
// a second feed selector or fetching a public quote URL directly.
func TestPublicQuotesStayInMarket(t *testing.T) {
	set := token.NewFileSet()
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == "market" || d.Name() == "testdata" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(set, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.BasicLit:
				for _, host := range []string{"api.nasdaq.com", "finance.yahoo.com", "cdn.cboe.com", "cdn-api.cboe.com"} {
					if x.Kind == token.STRING && strings.Contains(x.Value, host) {
						t.Errorf("%s: public feed URL outside Market", set.Position(x.Pos()))
					}
				}
			case *ast.SelectorExpr:
				switch x.Sel.Name {
				case "YahooCandles", "ChartCandles", "DecodeMarketCandles", "DecodeIndexCandles", "ReadSPYPreviousClose", "ReadYahooFallbackCloses", "SaveCloses":
					t.Errorf("%s: use Chart, Research or LookupClose instead of %s", set.Position(x.Pos()), x.Sel.Name)
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
