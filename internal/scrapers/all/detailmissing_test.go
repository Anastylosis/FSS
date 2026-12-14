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

// detailMissingUses lists every non-test Go file under root that names the
// DetailMissing field. scraper.SceneWithoutDetail is the only way a scraper
// may mark a scene, because it also carries the error that cost the detail.
func detailMissingUses(t *testing.T, root string) []string {
	t.Helper()
	var uses []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, 0)
		if perr != nil {
			t.Errorf("parsing %s: %v", path, perr)
			return nil
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "DetailMissing" {
				uses = append(uses, filepath.ToSlash(path)+":"+strconv.Itoa(fset.Position(id.Pos()).Line))
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walking %s: %v", root, err)
	}
	return uses
}

func TestScrapersMarkDetailMissingThroughConstructor(t *testing.T) {
	for _, use := range detailMissingUses(t, "..") {
		t.Errorf("%s: DetailMissing named in a scraper; send the scene with scraper.SceneWithoutDetail(scene, err) instead", use)
	}
}

func TestDetailMissingScanFindsAssignments(t *testing.T) {
	dir := t.TempDir()
	src := "package x\n\nfunc f(s *S) { s.DetailMissing = true; _ = S{DetailMissing: true} }\n"
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := detailMissingUses(t, dir); len(got) != 2 {
		t.Errorf("uses = %v, want both the assignment and the literal", got)
	}
}
