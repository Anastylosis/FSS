package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const scrapersImportPrefix = "github.com/Anastylosis/FSS/internal/scrapers/"

// knownWalkAllowed lists packages that make requests yet never ask Known and
// never reach Paginate or Crawl, each with the reason. An entry must stay
// true: the test below fails on one that no longer needs it.
var knownWalkAllowed = map[string]string{
	"camsoda":         "the whole catalogue is one response, not date-ordered, and is deliberately re-emitted whole on every run (see ListScenes)",
	"loyalfans":       "the cursor listing is not date-ordered and the pages carry whole scenes, so it clears both known maps and re-walks (see run)",
	"nextdooramateur": "the alphabetical index gives no order that makes a stored ID mean the rest is stored; every preview is fetched",
}

func init() {
	// The response is already fetched when a stored scene could be dropped, so
	// dropping saves no request and would lose price and field updates.
	for _, p := range []string{"a1c", "danishfemdom", "defloration", "dezyred", "fetishkitsch", "ladyboyplay",
		"mooduniverse", "nerdpervert", "nvg", "realitystudioutil", "stylerotica"} {
		knownWalkAllowed[p] = "single response with no detail requests: stored scenes are re-emitted, which saves nothing to skip and keeps price and field updates"
	}
	for _, p := range []string{"lustreality", "sinnistar"} {
		knownWalkAllowed[p] = "the scene ID is only on the page that is fetched anyway, so stored scenes are re-emitted rather than skipped"
	}
}

// knownWalkHelpers are packages that fetch but are not scrapers: they never
// emit a scene.
var knownWalkHelpers = map[string]string{
	"sitemapwalk": "fetches sitemaps for the scrapers that walk them",
	"testutil":    "live-check helpers for integration tests",
}

// knownWalkProblems reports every package directly under root that makes
// requests but never reaches a known-scene check: no call to Known, Paginate,
// Crawl or StoppedEarly in it, and none in a function of a sibling package it
// calls into. Such a scraper re-emits every stored scene on an incremental run
// and no guard on Known or Paginate can see it.
func knownWalkProblems(t *testing.T, root string, allowed map[string]string) (problems, stale []string) {
	t.Helper()
	pkgs := loadWalkPackages(t, root)

	walkers := map[string]map[string]bool{}
	for name := range pkgs {
		walkers[name] = map[string]bool{}
	}
	for changed := true; changed; {
		changed = false
		for name, p := range pkgs {
			for _, fn := range p.funcs {
				if walkers[name][fn.name] {
					continue
				}
				if fn.reachesWalker(name, p, walkers) {
					walkers[name][fn.name] = true
					changed = true
				}
			}
		}
	}

	var names []string
	for name := range pkgs {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		p := pkgs[name]
		if _, ok := knownWalkHelpers[name]; ok {
			continue
		}
		_, listed := allowed[name]
		switch blind := p.requests && len(walkers[name]) == 0; {
		case blind && !listed:
			problems = append(problems, name)
		case !blind && listed:
			stale = append(stale, name)
		}
	}
	return problems, stale
}

type walkFunc struct {
	name   string
	signal bool
	// calls maps a qualifier (an imported sibling package, "" for a bare
	// call, "." for a method on some value) to the names called through it.
	calls map[string][]string
}

type walkPackage struct {
	requests bool
	siblings map[string]bool
	funcs    []walkFunc
}

func (fn walkFunc) reachesWalker(self string, p *walkPackage, walkers map[string]map[string]bool) bool {
	if fn.signal {
		return true
	}
	for q, names := range fn.calls {
		for _, n := range names {
			switch q {
			case "":
				if walkers[self][n] {
					return true
				}
			case ".":
				if walkers[self][n] {
					return true
				}
				for other := range p.siblings {
					if walkers[other][n] {
						return true
					}
				}
			default:
				if walkers[q][n] {
					return true
				}
			}
		}
	}
	return false
}

var requestCalls = map[string]bool{"Do": true, "DoJSON": true, "DoWithStatus": true, "NewRequest": true, "NewRequestWithContext": true}
var knownSignals = map[string]bool{"Known": true, "Paginate": true, "Crawl": true, "StoppedEarly": true}

func loadWalkPackages(t *testing.T, root string) map[string]*walkPackage {
	t.Helper()
	dirs, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	pkgs := map[string]*walkPackage{}
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(root, d.Name(), "*.go"))
		p := &walkPackage{siblings: map[string]bool{}}
		for _, file := range files {
			if strings.HasSuffix(file, "_test.go") {
				continue
			}
			f, perr := parser.ParseFile(token.NewFileSet(), file, nil, 0)
			if perr != nil {
				t.Fatal(perr)
			}
			imports := map[string]string{}
			for _, im := range f.Imports {
				ip, _ := strconv.Unquote(im.Path.Value)
				if !strings.HasPrefix(ip, scrapersImportPrefix) {
					continue
				}
				alias := path.Base(ip)
				if im.Name != nil {
					alias = im.Name.Name
				}
				imports[alias] = strings.TrimPrefix(ip, scrapersImportPrefix)
				p.siblings[imports[alias]] = true
			}
			for _, decl := range f.Decls {
				fd, ok := decl.(*ast.FuncDecl)
				if !ok || fd.Body == nil {
					continue
				}
				fn := walkFunc{name: fd.Name.Name, calls: map[string][]string{}}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					switch fun := call.Fun.(type) {
					case *ast.Ident:
						fn.calls[""] = append(fn.calls[""], fun.Name)
					case *ast.SelectorExpr:
						if requestCalls[fun.Sel.Name] {
							p.requests = true
						}
						if knownSignals[fun.Sel.Name] {
							fn.signal = true
						}
						q := "."
						if id, ok := fun.X.(*ast.Ident); ok {
							if sib, ok := imports[id.Name]; ok {
								q = sib
							}
						}
						fn.calls[q] = append(fn.calls[q], fun.Sel.Name)
					}
					return true
				})
				p.funcs = append(p.funcs, fn)
			}
		}
		pkgs[d.Name()] = p
	}
	return pkgs
}

func TestScrapersMakingRequestsAskKnownScenes(t *testing.T) {
	problems, stale := knownWalkProblems(t, "..", knownWalkAllowed)
	for _, p := range problems {
		t.Errorf("%s: makes requests but never asks opts.Known, nor reaches scraper.Paginate or scraper.Crawl, nor a helper that does; skip stored cards before their detail request and send StoppedEarly, or add it to knownWalkAllowed with the reason", p)
	}
	for _, p := range stale {
		t.Errorf("%s: listed in knownWalkAllowed but it now asks known scenes; remove the entry", p)
	}
}

func TestKnownWalkScanFindsABlindScraper(t *testing.T) {
	dir := t.TempDir()
	write := func(pkg, src string) {
		if err := os.MkdirAll(filepath.Join(dir, pkg), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, pkg, pkg+".go"), []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("blind", "package blind\n\nfunc run(c C) { httpx.Do(c) }\n")
	write("asks", "package asks\n\nfunc run(c C, o O) { httpx.Do(c); _ = o.Known(\"s\", \"a\") }\n")
	write("pool", "package pool\n\nfunc Run(o O) { handle(o) }\n\nfunc handle(o O) { o.Known(\"s\", \"a\") }\n")
	write("viapool", "package viapool\n\nimport \"github.com/Anastylosis/FSS/internal/scrapers/pool\"\n\nfunc run(c C, o O) { httpx.Do(c); pool.Run(o) }\n")
	write("onlyparses", "package onlyparses\n\nimport \"github.com/Anastylosis/FSS/internal/scrapers/pool\"\n\nfunc run(c C) { httpx.Do(c); pool.Fetch(c) }\n")
	write("norequest", "package norequest\n\nfunc parse() {}\n")

	got, stale := knownWalkProblems(t, dir, map[string]string{"asks": "stale"})
	sort.Strings(got)
	if want := "blind onlyparses"; strings.Join(got, " ") != want {
		t.Errorf("flagged %v, want %q", got, want)
	}
	if len(stale) != 1 || stale[0] != "asks" {
		t.Errorf("stale = %v, want [asks]", stale)
	}
}
