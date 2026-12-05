package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pacingAllowed lists files whose timers are not request pacing. Anything else
// under internal/scrapers must call scraper.Pace so `--delay` is shared across
// workers (see "`--delay` paces the run" in CLAUDE.md).
var pacingAllowed = map[string]string{
	"testutil/validate.go": "test harness: a fixed pause between live requests and a cancellation-drain timeout, not scraper traffic",
}

func TestScrapersPaceThroughPacer(t *testing.T) {
	root := filepath.Join("..")
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, root+string(filepath.Separator)))
		if _, ok := pacingAllowed[rel]; ok {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Errorf("parsing %s: %v", path, perr)
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "time" &&
				(sel.Sel.Name == "After" || sel.Sel.Name == "Sleep" || sel.Sel.Name == "NewTimer") {
				t.Errorf("%s:%d: time.%s in a scraper; pace requests with scraper.Pace(ctx, delay) "+
					"so workers share one schedule, or add the file to pacingAllowed with a reason",
					rel, fset.Position(call.Pos()).Line, sel.Sel.Name)
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
}
