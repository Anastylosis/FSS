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

// knownDirectAllowed lists files that index opts.KnownIDs directly on
// purpose, each with the reason.
var knownDirectAllowed = map[string]string{}

// knownDirectReads reports every X.KnownIDs[...] index under root. KnownIDs
// is withheld on a multi-site studio, so a scraper that reads it directly
// loses its early stop there; opts.Known(siteID, id) reads whichever map
// applies.
func knownDirectReads(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if _, ok := knownDirectAllowed[filepath.ToSlash(rel)]; ok {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			return perr
		}
		ast.Inspect(f, func(n ast.Node) bool {
			ix, ok := n.(*ast.IndexExpr)
			if !ok {
				return true
			}
			if sel, ok := ix.X.(*ast.SelectorExpr); ok && sel.Sel.Name == "KnownIDs" {
				found = append(found, filepath.ToSlash(rel)+":"+fset.Position(ix.Pos()).String())
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestScrapersAskKnownNotKnownIDs(t *testing.T) {
	for _, p := range knownDirectReads(t, "..") {
		t.Error(p + ": reads KnownIDs directly; ask opts.Known(siteID, id), which also works on a multi-site studio")
	}
}

func TestKnownDirectScanFindsAnIndex(t *testing.T) {
	dir := t.TempDir()
	src := `package x

func bad(o O) bool { return o.KnownIDs["a"] }

func good(o O) bool { return o.Known("s", "a") || len(o.KnownIDs) > 0 }
`
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := knownDirectReads(t, dir); len(got) != 1 {
		t.Errorf("reads = %v, want exactly the one in bad", got)
	}
}
