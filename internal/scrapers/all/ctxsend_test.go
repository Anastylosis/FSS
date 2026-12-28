package all

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// Every send to a scraper's output channel must sit in a select that also
// selects on ctx.Done() (see CONTRIBUTING.md). Deleting the guard breaks no
// other test — the scrape still works — and the cost is a goroutine that keeps
// fetching pages nobody will read, one per cancelled scrape.
//
// The check is type-based: a send counts when its channel's element type is
// scraper.SceneResult, whatever the channel or value is called, so sends
// through helper parameters and struct fields are seen too. It is guarded when
// it is a case of a select with a receive from Done() on a context.Context.
// Dependencies come from the build cache's export data (`go list -export`), so
// only the scanned packages are type-checked from source.
func TestScraperSendsAreGuardedByContext(t *testing.T) {
	start := time.Now()
	pkgs, imp := loadScraperPackages(t)

	var total int
	got := map[string][]token.Position{}
	for _, p := range pkgs {
		sends, err := checkSends(p, imp)
		if err != nil {
			t.Fatalf("%s: %v", p.ImportPath, err)
		}
		for _, s := range sends {
			total++
			if !s.guarded {
				got[s.key] = append(got[s.key], s.pos)
			}
		}
	}

	for _, problem := range allowListProblems(got, unguardedSendAllowed) {
		t.Error(problem)
	}

	t.Logf("%d packages, %d SceneResult sends checked, %d allow-listed sites, %s",
		len(pkgs), total, len(unguardedSendAllowed), time.Since(start).Round(time.Millisecond))
	if total < minSceneResultSends {
		t.Errorf("found %d SceneResult sends, want at least %d — the matcher has stopped "+
			"seeing sends (or many moved behind scraper.Paginate/Crawl: lower the floor)",
			total, minSceneResultSends)
	}
}

// allowListProblems compares the unguarded sends found, by file:function,
// with the allow-list: unlisted sends, changed counts and stale entries.
func allowListProblems(found map[string][]token.Position, allowed map[string]allowedSends) []string {
	var problems []string
	for key, sites := range found {
		a, ok := allowed[key]
		switch {
		case !ok:
			for _, pos := range sites {
				problems = append(problems, fmt.Sprintf("%s:%d: send to a SceneResult channel is "+
					"not inside a select with case <-ctx.Done() — on cancellation this blocks "+
					"forever and leaks the scraper goroutine; see CONTRIBUTING.md", pos.Filename, pos.Line))
			}
		case a.n != len(sites):
			problems = append(problems, fmt.Sprintf("%s: %d unguarded sends, allow-list says %d — "+
				"update unguardedSendAllowed", key, len(sites), a.n))
		}
	}
	for key := range allowed {
		if _, ok := found[key]; !ok {
			problems = append(problems, fmt.Sprintf("%s: allow-listed but has no unguarded send "+
				"any more — remove the entry", key))
		}
	}
	sort.Strings(problems)
	return problems
}

func TestAllowListProblems(t *testing.T) {
	pos := token.Position{Filename: "a/a.go", Line: 7}
	found := map[string][]token.Position{
		"a/a.go:run":   {pos},
		"b/b.go:fetch": {pos, pos},
		"c/c.go:ok":    {pos},
	}
	allowed := map[string]allowedSends{
		"b/b.go:fetch": {n: 1, why: "x"},
		"c/c.go:ok":    {n: 1, why: "x"},
		"d/d.go:gone":  {n: 1, why: "x"},
	}
	got := strings.Join(allowListProblems(found, allowed), "\n")
	for _, want := range []string{"a/a.go:7: send", "b/b.go:fetch: 2 unguarded sends, allow-list says 1",
		"d/d.go:gone: allow-listed but has no unguarded send"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "c/c.go") {
		t.Errorf("a matching entry was reported:\n%s", got)
	}
}

// minSceneResultSends keeps a broken matcher from passing vacuously. It sits well
// under today's count because each scraper moved onto scraper.Crawl removes sends.
const minSceneResultSends = 700

const (
	modulePath  = "github.com/Anastylosis/FSS"
	scraperPath = modulePath + "/scraper"
)

type listedPackage struct {
	ImportPath string
	Dir        string
	Export     string
	GoFiles    []string
	Standard   bool
}

// loadScraperPackages lists every non-test package under internal/scrapers and
// scraper, and returns an importer over the export data of all their deps.
func loadScraperPackages(t *testing.T) ([]listedPackage, types.Importer) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "list", "-export", "-deps",
		"-json=ImportPath,Dir,Export,GoFiles,Standard",
		"./internal/scrapers/...", "./scraper/...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, stderr.String())
	}

	exports := map[string]string{}
	var targets []listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPackage
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decoding go list output: %v", err)
		}
		exports[p.ImportPath] = p.Export
		if p.Standard || len(p.GoFiles) == 0 {
			continue
		}
		// By import path: on Windows a dependency can sit on another drive.
		rel, ok := strings.CutPrefix(p.ImportPath, modulePath+"/")
		if !ok {
			continue
		}
		if rel == "scraper" || strings.HasPrefix(rel, "scraper/") || strings.HasPrefix(rel, "internal/scrapers/") {
			targets = append(targets, p)
		}
	}
	if len(targets) == 0 {
		t.Fatal("go list returned no scraper packages")
	}
	imp := importer.ForCompiler(token.NewFileSet(), "gc", func(path string) (io.ReadCloser, error) {
		f := exports[path]
		if f == "" {
			return nil, fmt.Errorf("no export data for %q", path)
		}
		return os.Open(f)
	})
	return targets, imp
}

type sendSite struct {
	key     string // module-relative file:function, stable across line shifts
	pos     token.Position
	guarded bool
}

func checkSends(p listedPackage, imp types.Importer) ([]sendSite, error) {
	fset := token.NewFileSet()
	var files []*ast.File
	for _, name := range p.GoFiles {
		f, err := parser.ParseFile(fset, filepath.Join(p.Dir, name), nil, parser.SkipObjectResolution)
		if err != nil {
			return nil, err
		}
		files = append(files, f)
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Uses:       map[*ast.Ident]types.Object{},
	}
	conf := types.Config{Importer: imp}
	if _, err := conf.Check(p.ImportPath, fset, files, info); err != nil {
		return nil, err
	}
	rel := strings.TrimPrefix(p.ImportPath, modulePath+"/")
	return findSends(fset, files, info, rel), nil
}

// findSends returns every send on a channel of scraper.SceneResult in files,
// each marked guarded when it is a case of a select that also receives from a
// context's Done().
func findSends(fset *token.FileSet, files []*ast.File, info *types.Info, relDir string) []sendSite {
	guarded := map[*ast.SendStmt]bool{}
	var sites []sendSite
	for _, f := range files {
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectStmt)
			if !ok || !selectsOnContextDone(sel, info) {
				return true
			}
			for _, c := range sel.Body.List {
				if s, ok := c.(*ast.CommClause).Comm.(*ast.SendStmt); ok {
					guarded[s] = true
				}
			}
			return true
		})
		file := relDir + "/" + filepath.Base(fset.Position(f.Pos()).Filename)
		for _, d := range f.Decls {
			fn := "<package>"
			if fd, ok := d.(*ast.FuncDecl); ok {
				fn = funcName(fd)
			}
			ast.Inspect(d, func(n ast.Node) bool {
				s, ok := n.(*ast.SendStmt)
				if !ok || !isSceneResultChan(info.TypeOf(s.Chan)) {
					return true
				}
				sites = append(sites, sendSite{
					key:     file + ":" + fn,
					pos:     fset.Position(s.Arrow),
					guarded: guarded[s],
				})
				return true
			})
		}
	}
	return sites
}

// Known gaps, left alone: a send on a channel whose element type is a type
// parameter (chan T instantiated with SceneResult) is not seen by
// isSceneResultChan, a context passed as a type parameter is judged by its
// constraint's method set only, and a receiver held in a variable
// (done := context.Background().Done()) is not examined.
func selectsOnContextDone(sel *ast.SelectStmt, info *types.Info) bool {
	for _, c := range sel.Body.List {
		var x ast.Expr
		switch comm := c.(*ast.CommClause).Comm.(type) {
		case *ast.ExprStmt:
			x = comm.X
		case *ast.AssignStmt:
			if len(comm.Rhs) == 1 {
				x = comm.Rhs[0]
			}
		}
		recv, ok := ast.Unparen(x).(*ast.UnaryExpr)
		if !ok || recv.Op != token.ARROW {
			continue
		}
		call, ok := ast.Unparen(recv.X).(*ast.CallExpr)
		if !ok || len(call.Args) != 0 {
			continue
		}
		fun, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
		if ok && fun.Sel.Name == "Done" && isContext(info.TypeOf(fun.X)) && !neverCancels(fun.X, info) {
			return true
		}
	}
	return false
}

// neverCancels reports a receiver that is syntactically a call to
// context.Background, context.TODO or context.WithoutCancel: its Done() never
// fires, so selecting on it guards nothing.
func neverCancels(x ast.Expr, info *types.Info) bool {
	call, ok := ast.Unparen(x).(*ast.CallExpr)
	if !ok {
		return false
	}
	fn, ok := ast.Unparen(call.Fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	pkg, ok := ast.Unparen(fn.X).(*ast.Ident)
	if !ok {
		return false
	}
	pn, ok := info.Uses[pkg].(*types.PkgName)
	if !ok || pn.Imported().Path() != "context" {
		return false
	}
	switch fn.Sel.Name {
	case "Background", "TODO", "WithoutCancel":
		return true
	}
	return false
}

func isSceneResultChan(t types.Type) bool {
	if t == nil {
		return false
	}
	ch, ok := t.Underlying().(*types.Chan)
	return ok && isNamed(ch.Elem(), scraperPath, "SceneResult")
}

// isContext accepts context.Context and any type with its full method set.
func isContext(t types.Type) bool {
	if t == nil {
		return false
	}
	if isNamed(t, "context", "Context") {
		return true
	}
	ms := types.NewMethodSet(t)
	for _, m := range []string{"Deadline", "Done", "Err", "Value"} {
		if ms.Lookup(nil, m) == nil {
			return false
		}
	}
	return true
}

func isNamed(t types.Type, pkg, name string) bool {
	n, ok := types.Unalias(t).(*types.Named)
	return ok && n.Obj().Pkg() != nil && n.Obj().Pkg().Path() == pkg && n.Obj().Name() == name
}

func funcName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	recv := fd.Recv.List[0].Type
	if ix, ok := recv.(*ast.IndexExpr); ok {
		recv = ix.X
	}
	if st, ok := recv.(*ast.StarExpr); ok {
		x := st.X
		if ix, ok := x.(*ast.IndexExpr); ok {
			x = ix.X
		}
		return "(*" + exprName(x) + ")." + fd.Name.Name
	}
	return exprName(recv) + "." + fd.Name.Name
}

func exprName(e ast.Expr) string {
	if id, ok := e.(*ast.Ident); ok {
		return id.Name
	}
	return "?"
}

// TestFindSendsMatchesByType pins the matcher on shapes a text match missed
// or misjudged.
func TestFindSendsMatchesByType(t *testing.T) {
	_, imp := loadScraperPackages(t)
	const src = `package fixture

import (
	"context"

	"github.com/Anastylosis/FSS/scraper"
)

type holder struct{ out chan<- scraper.SceneResult }

type notCtx struct{ d chan struct{} }

func (n notCtx) Done() <-chan struct{} { return n.d }

func viaVariable(ctx context.Context, out chan<- scraper.SceneResult) {
	res := scraper.Progress(1)
	out <- res // unguarded
}

func viaField(h holder) {
	h.out <- scraper.SceneResult{} // unguarded
}

func viaHelper(results chan scraper.SceneResult, r scraper.SceneResult) {
	results <- r // unguarded
}

func fakeDone(n notCtx, out chan<- scraper.SceneResult) {
	select {
	case out <- scraper.Progress(1): // unguarded: Done is not a context's
	case <-n.Done():
	}
}

func guarded(c context.Context, h holder) {
	select {
	case h.out <- scraper.Progress(1):
	case <-c.Done():
	}
	select {
	case h.out <- scraper.Progress(2):
	case _, ok := <-c.Done():
		_ = ok
	}
}

func neverFires(ctx context.Context, out chan<- scraper.SceneResult) {
	select {
	case out <- scraper.Progress(1): // unguarded: Background never cancels
	case <-context.Background().Done():
	}
	select {
	case out <- scraper.Progress(2): // unguarded
	case <-context.TODO().Done():
	}
	select {
	case out <- scraper.Progress(3): // unguarded: WithoutCancel never cancels
	case <-context.WithoutCancel(ctx).Done():
	}
	select {
	case out <- scraper.Progress(4): // guarded: WithCancel can
	case <-ctx.Done():
	}
}

func otherChannel(work chan int) {
	work <- 1 // not a SceneResult channel
}
`
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "fixture.go", src, parser.ParseComments)
	if err != nil {
		t.Fatal(err)
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Uses:       map[*ast.Ident]types.Object{},
	}
	if _, err := (&types.Config{Importer: imp}).Check("fixture", fset, []*ast.File{f}, info); err != nil {
		t.Fatal(err)
	}
	var unguarded, ok []string
	for _, s := range findSends(fset, []*ast.File{f}, info, "fixture") {
		if s.guarded {
			ok = append(ok, s.key)
		} else {
			unguarded = append(unguarded, s.key)
		}
	}
	sort.Strings(unguarded)
	want := []string{"fixture/fixture.go:fakeDone", "fixture/fixture.go:neverFires",
		"fixture/fixture.go:neverFires", "fixture/fixture.go:neverFires",
		"fixture/fixture.go:viaField", "fixture/fixture.go:viaHelper", "fixture/fixture.go:viaVariable"}
	if strings.Join(unguarded, ",") != strings.Join(want, ",") {
		t.Errorf("unguarded = %v, want %v", unguarded, want)
	}
	if len(ok) != 3 {
		t.Errorf("guarded = %v, want the two sends in guarded() and the last in neverFires()", ok)
	}
}
