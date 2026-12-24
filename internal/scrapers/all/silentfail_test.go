package all

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// scraperFiles parses every non-test Go file under root.
func scraperFiles(t *testing.T, root string, fn func(rel string, fset *token.FileSet, f *ast.File)) {
	t.Helper()
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		f, perr := parser.ParseFile(fset, path, nil, parser.ParseComments)
		if perr != nil {
			return perr
		}
		rel, _ := filepath.Rel(root, path)
		fn(filepath.ToSlash(rel), fset, f)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func isSel(e ast.Expr, pkg, name string) bool {
	sel, ok := e.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != name {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == pkg
}

var dateWordRe = regexp.MustCompile(`(?i)\bdates?\b|\bdate_gmt\b`)

// fatalDateAllowed lists date errors that are fatal on purpose, by file.
var fatalDateAllowed = map[string]string{
	"classmedia/classmedia.go":       "a detail page without its release date line means the layout changed",
	"aromaplanning/aromaplanning.go": "the release-date index page is a listing; without it the walk has nothing to order",
}

// fatalDateErrors reports scraper.ParseError(url, fmt.Errorf("...date...")) calls
// that are not the direct argument of scraper.NonFatal. A date the scraper
// cannot read sits beside a complete scene; sent unwrapped it makes the run
// incomplete, and on --full or --refresh it does so on every run.
func fatalDateErrors(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	scraperFiles(t, root, func(rel string, fset *token.FileSet, f *ast.File) {
		if _, ok := fatalDateAllowed[rel]; ok {
			return
		}
		wrapped := map[ast.Node]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			if isSel(call.Fun, "scraper", "NonFatal") && len(call.Args) == 1 {
				wrapped[call.Args[0]] = true
			}
			if !isSel(call.Fun, "scraper", "ParseError") || len(call.Args) != 2 || wrapped[call] {
				return true
			}
			// An error carried in a variable or field named for a date
			// (dateErr, c.badDate) is the same thing built elsewhere.
			if _, isCall := call.Args[1].(*ast.CallExpr); !isCall {
				if name := dateIdent(call.Args[1]); name != "" {
					found = append(found, rel+":"+strconv.Itoa(fset.Position(call.Pos()).Line)+": "+name)
				}
				return true
			}
			inner, ok := call.Args[1].(*ast.CallExpr)
			if !ok || len(inner.Args) == 0 {
				return true
			}
			if !isSel(inner.Fun, "fmt", "Errorf") && !isSel(inner.Fun, "errors", "New") {
				return true
			}
			lit, ok := inner.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				return true
			}
			msg, _ := strconv.Unquote(lit.Value)
			if dateWordRe.MatchString(msg) {
				found = append(found, rel+":"+strconv.Itoa(fset.Position(call.Pos()).Line)+": "+msg)
			}
			return true
		})
	})
	sort.Strings(found)
	return found
}

// dateIdent returns the first identifier in e whose name mentions a date.
func dateIdent(e ast.Expr) string {
	name := ""
	ast.Inspect(e, func(n ast.Node) bool {
		if id, ok := n.(*ast.Ident); ok && name == "" && strings.Contains(strings.ToLower(id.Name), "date") {
			name = id.Name
		}
		return name == ""
	})
	return name
}

func TestDateErrorsAreNonFatal(t *testing.T) {
	for _, p := range fatalDateErrors(t, "..") {
		t.Error(p + ": a date error beside a complete scene must be scraper.NonFatal(...), or the run counts as incomplete (allow-list: fatalDateAllowed)")
	}
}

func TestFatalDateScanFindsAnUnwrappedError(t *testing.T) {
	dir := t.TempDir()
	src := `package x

func bad() error { return scraper.ParseError("u", fmt.Errorf("unreadable date %q", "x")) }

func good() error { return scraper.NonFatal(scraper.ParseError("u", fmt.Errorf("unreadable date %q", "x"))) }

func other() error { return scraper.ParseError("u", fmt.Errorf("no update cards")) }

func viaVar(d struct{ dateErr error }) error { return scraper.ParseError("u", d.dateErr) }

func viaVarGood(dateErr error) error { return scraper.NonFatal(scraper.ParseError("u", dateErr)) }
`
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	got := fatalDateErrors(t, dir)
	if len(got) != 2 || !strings.Contains(got[0], ":3:") || !strings.Contains(got[1], ":9:") {
		t.Errorf("found %v, want the calls in bad and viaVar", got)
	}
}

// droppedDateParses reports assignments that discard the error of a date
// parse: `x, _ := time.Parse(...)` and the parseutil date helpers.
func droppedDateParses(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	scraperFiles(t, root, func(rel string, fset *token.FileSet, f *ast.File) {
		ast.Inspect(f, func(n ast.Node) bool {
			as, ok := n.(*ast.AssignStmt)
			if !ok || len(as.Lhs) != 2 || len(as.Rhs) != 1 {
				return true
			}
			if id, ok := as.Lhs[1].(*ast.Ident); !ok || id.Name != "_" {
				return true
			}
			call, ok := as.Rhs[0].(*ast.CallExpr)
			if !ok {
				return true
			}
			name := ""
			switch fn := call.Fun.(type) {
			case *ast.SelectorExpr:
				if x, ok := fn.X.(*ast.Ident); ok {
					name = x.Name + "." + fn.Sel.Name
				}
			case *ast.Ident:
				name = fn.Name
			}
			if name == "time.Parse" || name == "time.ParseInLocation" ||
				(strings.HasPrefix(name, "parseutil.") && strings.Contains(name, "Date")) {
				found = append(found, rel+":"+strconv.Itoa(fset.Position(as.Pos()).Line)+": "+name)
			}
			return true
		})
	})
	sort.Strings(found)
	return found
}

// fetchNameRe matches the callee names that make a request or walk a listing;
// a dropped error from anything else (url.Parse, a charset decoder, a date
// helper) is not a hidden fetch failure.
var fetchNameRe = regexp.MustCompile(`(?i)^(fetch|get|do|post|load|request|download|scrape|list|collect|walk|enrich|resolve|lookup|discover)`)

func calleeName(e ast.Expr) string {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return ""
	}
	switch fn := call.Fun.(type) {
	case *ast.SelectorExpr:
		if x, ok := fn.X.(*ast.Ident); ok && (x.Name == "url" || x.Name == "time" || x.Name == "json" || x.Name == "strconv" || x.Name == "parseutil") {
			return ""
		}
		return fn.Sel.Name
	case *ast.Ident:
		return fn.Name
	}
	return ""
}

// droppedErrBranches reports `if err != nil { ... }` bodies after a fetching
// call that neither use the error (outside scraper.Debugf) nor do anything
// but log, continue, break or return: the shape of a swallowed failure.
func droppedErrBranches(t *testing.T, root string) []string {
	t.Helper()
	var found []string
	scraperFiles(t, root, func(rel string, fset *token.FileSet, f *ast.File) {
		if strings.HasPrefix(rel, "testutil/") {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			block, ok := n.(*ast.BlockStmt)
			if !ok {
				return true
			}
			for i, st := range block.List {
				ifs, ok := st.(*ast.IfStmt)
				if !ok || ifs.Else != nil || len(ifs.Body.List) == 0 {
					continue
				}
				bin, ok := ifs.Cond.(*ast.BinaryExpr)
				if !ok || bin.Op != token.NEQ {
					continue
				}
				errID, ok := bin.X.(*ast.Ident)
				if !ok || !strings.HasSuffix(strings.ToLower(errID.Name), "err") {
					continue
				}
				if nilID, ok := bin.Y.(*ast.Ident); !ok || nilID.Name != "nil" {
					continue
				}
				// The call that produced the error: the if's own init, or the
				// statement just before it.
				src := ifs.Init
				if src == nil && i > 0 {
					src = block.List[i-1]
				}
				as, ok := src.(*ast.AssignStmt)
				if !ok || len(as.Rhs) != 1 || !fetchNameRe.MatchString(calleeName(as.Rhs[0])) {
					continue
				}
				if optionalMarked(fset, f.Comments, ifs) || !onlyLogsOrLeaves(ifs.Body, errID.Name) {
					continue
				}
				found = append(found, rel+":"+strconv.Itoa(fset.Position(ifs.Pos()).Line)+": "+calleeName(as.Rhs[0]))
			}
			return true
		})
	})
	sort.Strings(found)
	return found
}

func onlyLogsOrLeaves(body *ast.BlockStmt, errName string) bool {
	for _, st := range body.List {
		switch s := st.(type) {
		case *ast.BranchStmt:
		case *ast.ReturnStmt:
			if usesIdent(s, errName) {
				return false
			}
		case *ast.ExprStmt:
			call, ok := s.X.(*ast.CallExpr)
			if !ok || !isSel(call.Fun, "scraper", "Debugf") {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// optionalMarked reports a comment starting "Optional" on the line above the
// if statement or inside its body: the author's word that losing this result
// costs nothing worth reporting.
func optionalMarked(fset *token.FileSet, comments []*ast.CommentGroup, ifs *ast.IfStmt) bool {
	first, last := fset.Position(ifs.Pos()).Line-1, fset.Position(ifs.End()).Line
	for _, cg := range comments {
		line := fset.Position(cg.End()).Line
		if line < first || line > last {
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(cg.Text()), "Optional") {
			return true
		}
	}
	return false
}

func usesIdent(n ast.Node, name string) bool {
	used := false
	ast.Inspect(n, func(c ast.Node) bool {
		if id, ok := c.(*ast.Ident); ok && id.Name == name {
			used = true
		}
		return !used
	})
	return used
}

// These two are reports, not gates: each hit needs a human to say whether the
// failure is optional. The ceilings only stop the counts from growing; lower
// them as packages are fixed (run with -v for the lists).
const (
	// 2026-12-08: all 15 sit in packages that check the same text again and
	// report it (the discard only feeds the scene field).
	droppedDateParseCeiling = 15
	// 2026-12-08: every hit was fixed or marked `// Optional:` with its reason.
	droppedErrBranchCeiling = 0
)

func TestSilentFailureReport(t *testing.T) {
	dates := droppedDateParses(t, "..")
	branches := droppedErrBranches(t, "..")
	t.Logf("%d date parses with the error discarded:\n  %s", len(dates), strings.Join(dates, "\n  "))
	t.Logf("%d error branches that only log, skip or return:\n  %s", len(branches), strings.Join(branches, "\n  "))
	if len(dates) > droppedDateParseCeiling {
		t.Errorf("%d discarded date-parse errors, ceiling %d", len(dates), droppedDateParseCeiling)
	}
	if len(branches) > droppedErrBranchCeiling {
		t.Errorf("%d swallowed error branches, ceiling %d", len(branches), droppedErrBranchCeiling)
	}
}
