package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// workerPaceAllowed lists packages whose goroutine fetches the check flags.
// Reasons start with "unpaced:" (a real defect to fix) or "heuristic:" (the
// check is wrong about the package).
var workerPaceAllowed = map[string]string{
	"nextdooramateur": "heuristic: the dispatcher loop paces each job before handing it to the workers",
}

const paceChainDepth = 3

type pkgFuncs map[string][]*ast.BlockStmt

// A goroutine that fetches without a scraper.Pace call on its way to the fetch
// ignores `--delay`. A `go` statement counts as a pool when it sits in a loop
// or follows a `.Add(` call in the same function, or is one of two or more
// consecutive `go f()` statements naming the same callee, and does not close a channel
// (a producer feeding the pool); a lone `go s.run(...)` or
// `scraper.Go(...)` is the listing walk and is skipped. A goroutine is paced
// when Pace (or a paced helper: scraper.Paginate, scraper.Crawl, any call into another
// internal/scrapers package) appears in its body or in a same-package callee
// between it and the fetch, to a depth of paceChainDepth. Functions and
// methods are keyed by bare name, so same-named methods share one entry.
func TestWorkerPoolsPace(t *testing.T) {
	entries, err := os.ReadDir("..")
	if err != nil {
		t.Fatal(err)
	}
	flagged := map[string]string{}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == "all" {
			continue
		}
		files, _ := filepath.Glob(filepath.Join("..", e.Name(), "*.go"))
		fset := token.NewFileSet()
		var parsed []*ast.File
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(fset, f, nil, parser.SkipObjectResolution)
			if err != nil {
				t.Fatalf("parsing %s: %v", f, err)
			}
			parsed = append(parsed, af)
		}
		if msg := unpacedPool(fset, parsed); msg != "" {
			flagged[e.Name()] = msg
		}
	}
	var names []string
	for n := range flagged {
		if _, ok := workerPaceAllowed[n]; !ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		t.Errorf("%s: %s; call scraper.Pace(ctx, opts.Delay) before each request or "+
			"add the package to workerPaceAllowed with a reason", n, flagged[n])
	}
	for n := range workerPaceAllowed {
		if _, ok := flagged[n]; !ok {
			t.Errorf("workerPaceAllowed lists %s, which the check no longer flags", n)
		}
	}
}

func unpacedPool(fset *token.FileSet, files []*ast.File) string {
	funcs := pkgFuncs{}
	for _, f := range files {
		for _, d := range f.Decls {
			if fd, ok := d.(*ast.FuncDecl); ok && fd.Body != nil {
				funcs[fd.Name.Name] = append(funcs[fd.Name.Name], fd.Body)
			}
		}
	}
	for _, f := range files {
		helpers := helperImports(f)
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			if msg := scanFunc(fset, fd, funcs, helpers); msg != "" {
				return msg
			}
		}
	}
	return ""
}

// helperImports returns the local names of imports of other scraper packages,
// whose pools are checked in their own package.
func helperImports(f *ast.File) map[string]bool {
	m := map[string]bool{}
	for _, imp := range f.Imports {
		p := strings.Trim(imp.Path.Value, `"`)
		if !strings.Contains(p, "/internal/scrapers/") {
			continue
		}
		name := p[strings.LastIndex(p, "/")+1:]
		if imp.Name != nil {
			name = imp.Name.Name
		}
		m[name] = true
	}
	return m
}

func scanFunc(fset *token.FileSet, fd *ast.FuncDecl, funcs pkgFuncs, helpers map[string]bool) string {
	var addPos []token.Pos
	ast.Inspect(fd.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if s, ok := c.Fun.(*ast.SelectorExpr); ok && s.Sel.Name == "Add" {
				addPos = append(addPos, c.Pos())
			}
		}
		return true
	})
	repeated := repeatedGoStmts(fd.Body)
	var msg string
	var walk func(n ast.Node, inLoop bool)
	walk = func(n ast.Node, inLoop bool) {
		ast.Inspect(n, func(c ast.Node) bool {
			if msg != "" || c == nil {
				return false
			}
			switch x := c.(type) {
			case *ast.ForStmt:
				walk(x.Body, true)
				return false
			case *ast.RangeStmt:
				walk(x.Body, true)
				return false
			case *ast.GoStmt:
				if !inLoop && !repeated[x] && (!anyBefore(addPos, x.Pos()) || closesChannel(x.Call)) {
					return true
				}
				var bodies []*ast.BlockStmt
				switch fn := x.Call.Fun.(type) {
				case *ast.FuncLit:
					bodies = []*ast.BlockStmt{fn.Body}
				case *ast.Ident:
					bodies = funcs[fn.Name]
				case *ast.SelectorExpr:
					bodies = funcs[fn.Sel.Name]
				}
				for _, b := range bodies {
					if unpaced(b, funcs, helpers, paceChainDepth) {
						msg = "goroutine at " + fset.Position(x.Pos()).String() + " fetches without scraper.Pace"
						return false
					}
				}
			case *ast.CallExpr:
				// errgroup-style g.Go(func() error {...}); scraper.Go is the walk
				s, ok := x.Fun.(*ast.SelectorExpr)
				if !ok || s.Sel.Name != "Go" || len(x.Args) != 1 || !inLoop {
					return true
				}
				if id, ok := s.X.(*ast.Ident); ok && id.Name == "scraper" {
					return true
				}
				if fl, ok := x.Args[0].(*ast.FuncLit); ok && unpaced(fl.Body, funcs, helpers, paceChainDepth) {
					msg = "errgroup goroutine at " + fset.Position(x.Pos()).String() + " fetches without scraper.Pace"
					return false
				}
			}
			return true
		})
	}
	walk(fd.Body, false)
	return msg
}

// closesChannel spots a producer: a lone goroutine that closes the work
// channel it feeds is the listing walk, not a pool worker.
func closesChannel(call *ast.CallExpr) bool {
	fl, ok := call.Fun.(*ast.FuncLit)
	if !ok {
		return false
	}
	found := false
	ast.Inspect(fl.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			if id, ok := c.Fun.(*ast.Ident); ok && id.Name == "close" {
				found = true
			}
		}
		return !found
	})
	return found
}

// repeatedGoStmts marks `go f()` statements that sit next to another `go` of
// the same named callee, which is a hand-unrolled pool.
func repeatedGoStmts(body *ast.BlockStmt) map[*ast.GoStmt]bool {
	m := map[*ast.GoStmt]bool{}
	ast.Inspect(body, func(n ast.Node) bool {
		b, ok := n.(*ast.BlockStmt)
		if !ok {
			return true
		}
		var run []*ast.GoStmt
		key := ""
		flush := func() {
			if len(run) >= 2 {
				for _, g := range run {
					m[g] = true
				}
			}
			run, key = nil, ""
		}
		for _, st := range b.List {
			g, ok := st.(*ast.GoStmt)
			k := ""
			if ok {
				switch fn := g.Call.Fun.(type) {
				case *ast.Ident:
					k = fn.Name
				case *ast.SelectorExpr:
					k = types.ExprString(fn)
				}
			}
			if k == "" || k != key {
				flush()
			}
			if k != "" {
				run, key = append(run, g), k
			}
		}
		flush()
		return true
	})
	return m
}

func anyBefore(ps []token.Pos, p token.Pos) bool {
	for _, q := range ps {
		if q < p {
			return true
		}
	}
	return false
}

// unpaced reports whether body reaches an HTTP fetch with no Pace on the way.
func unpaced(body *ast.BlockStmt, funcs pkgFuncs, helpers map[string]bool, depth int) bool {
	paced, fetch := false, false
	var callees []string
	ast.Inspect(body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch f := c.Fun.(type) {
		case *ast.Ident:
			if _, ok := funcs[f.Name]; ok {
				callees = append(callees, f.Name)
			}
		case *ast.SelectorExpr:
			name := f.Sel.Name
			if id, ok := f.X.(*ast.Ident); ok {
				switch {
				case id.Name == "scraper" && (name == "Pace" || name == "Paginate" || name == "Crawl"):
					paced = true
				case helpers[id.Name]:
					paced = true
				case id.Name == "httpx" && (name == "Do" || name == "DoWithStatus" || name == "DoJSON" || strings.HasPrefix(name, "Get")):
					fetch = true
				case id.Name == "http" && (name == "Get" || name == "Post" || name == "Head"):
					fetch = true
				}
			}
			if name == "Do" || name == "Get" || name == "Post" || name == "Head" {
				fetch = true
			}
			if _, ok := funcs[name]; ok {
				callees = append(callees, name)
			}
		}
		return true
	})
	if paced {
		return false
	}
	if fetch {
		return true
	}
	if depth == 0 {
		return false
	}
	for _, name := range callees {
		for _, b := range funcs[name] {
			if b != body && unpaced(b, funcs, helpers, depth-1) {
				return true
			}
		}
	}
	return false
}
