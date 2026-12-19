package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// knownResetAllowed lists files that clear KnownIDs without KnownScenes on
// purpose, each with the reason.
var knownResetAllowed = map[string]string{
	"treasureislandmedia/treasureislandmedia.go": "its sub-brands share one studio URL, so it drops the bare-ID map and lets Paginate stop on KnownScenes, which carries the SiteID",
}

// knownResetProblems reports every function under root that assigns nil to
// X.KnownIDs without also assigning nil to X.KnownScenes. Paginate honours
// KnownScenes whenever it is set, so clearing only KnownIDs leaves the early
// stop on.
func knownResetProblems(t *testing.T, root string) []string {
	t.Helper()
	var problems []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		if _, ok := knownResetAllowed[filepath.ToSlash(rel)]; ok {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Errorf("parsing %s: %v", path, perr)
			return nil
		}
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ids := map[string]token.Pos{}
			scenes := map[string]bool{}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok || as.Tok != token.ASSIGN || len(as.Lhs) != len(as.Rhs) {
					return true
				}
				for i, lhs := range as.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok {
						continue
					}
					if id, ok := as.Rhs[i].(*ast.Ident); !ok || id.Name != "nil" {
						continue
					}
					recv := exprString(sel.X)
					switch sel.Sel.Name {
					case "KnownIDs":
						ids[recv] = sel.Pos()
					case "KnownScenes":
						scenes[recv] = true
					}
				}
				return true
			})
			for recv, pos := range ids {
				if !scenes[recv] {
					problems = append(problems, filepath.ToSlash(path)+":"+strconv.Itoa(fset.Position(pos).Line)+
						": "+recv+".KnownIDs = nil without "+recv+".KnownScenes = nil in "+fd.Name.Name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return problems
}

func exprString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.SelectorExpr:
		return exprString(x.X) + "." + x.Sel.Name
	}
	return "?"
}

func TestScrapersClearKnownScenesWithKnownIDs(t *testing.T) {
	for _, p := range knownResetProblems(t, "..") {
		t.Error(p + "; Paginate still stops early on KnownScenes, so clear both")
	}
}

func TestKnownResetScanFindsLoneKnownIDs(t *testing.T) {
	dir := t.TempDir()
	src := `package x

func bad(o O) { o.KnownIDs = nil }

func good(o O) { o.KnownIDs = nil; o.KnownScenes = nil }
`
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := knownResetProblems(t, dir)
	if len(got) != 1 || !strings.Contains(got[0], "in bad") {
		t.Errorf("problems = %v, want only bad", got)
	}
}
