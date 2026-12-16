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

// A scraper that skips scenes found in opts.KnownIDs must send
// scraper.StoppedEarly(), or `fss scrape` reads the small incremental result as
// a coverage collapse and warns on every run (cmd/scrape_merge.go). Packages
// using scraper.Paginate or scraper.Crawl get the signal from it.
func TestScrapersSkippingKnownIDsReportStoppedEarly(t *testing.T) {
	root := filepath.Join("..")
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(root, d.Name(), "*.go"))
		var usesKnown, reports bool
		for _, path := range files {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			fset := token.NewFileSet()
			f, perr := parser.ParseFile(fset, path, nil, 0)
			if perr != nil {
				t.Errorf("parsing %s: %v", path, perr)
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.IndexExpr:
					if sel, ok := x.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "KnownIDs" {
						usesKnown = true
					}
				case *ast.CallExpr:
					sel, ok := x.Fun.(*ast.SelectorExpr)
					if !ok {
						break
					}
					switch sel.Sel.Name {
					case "StoppedEarly", "Paginate", "Crawl":
						reports = true
					case "Known":
						usesKnown = true
					}
				}
				return true
			})
		}
		if usesKnown && !reports {
			t.Errorf("%s reads opts.KnownIDs but never sends scraper.StoppedEarly() (and does not use scraper.Paginate or scraper.Crawl)", d.Name())
		}
	}
}
