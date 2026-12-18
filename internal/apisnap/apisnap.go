// Package apisnap renders the exported API of FSS's public packages as sorted
// text lines, and compares two renderings for importer-breaking changes.
//
// It works on syntax only (go/parser), so it needs no network, no module
// dependency and no compiling of the packages it describes.
package apisnap

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/printer"
	"go/token"
	"sort"
	"strconv"
	"strings"
)

// Packages lists the public packages (module-relative paths).
var Packages = []string{
	"scrapers/all", "scraper", "models", "match", "output", "parseutil", "nfo", "identify",
}

// Snapshot returns the sorted API lines of the package in dir.
//
// Parameter names are dropped from signatures: renaming one is not an
// importer-breaking change, so it must not read as one.
func Snapshot(dir string) ([]string, error) {
	ctx := build.Default
	// Fixed platform so the output is the same on every machine.
	ctx.GOOS, ctx.GOARCH, ctx.CgoEnabled = "linux", "amd64", false
	bp, err := ctx.ImportDir(dir, 0)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	var lines []string
	for _, name := range bp.GoFiles {
		f, err := parser.ParseFile(fset, dir+"/"+name, nil, 0)
		if err != nil {
			return nil, err
		}
		for _, d := range f.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				lines = append(lines, funcLines(fset, d)...)
			case *ast.GenDecl:
				lines = append(lines, genLines(fset, d)...)
			}
		}
	}
	sort.Strings(lines)
	return lines, nil
}

func render(fset *token.FileSet, n any) string {
	var b bytes.Buffer
	cfg := printer.Config{Mode: printer.UseSpaces, Tabwidth: 8}
	if err := cfg.Fprint(&b, fset, n); err != nil {
		return "?"
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// stripNames removes parameter and result names from every function type
// under n, expanding grouped names (a, b int) into one entry per value.
func stripNames(n ast.Node) {
	ast.Inspect(n, func(n ast.Node) bool {
		if ft, ok := n.(*ast.FuncType); ok {
			for _, fl := range []*ast.FieldList{ft.Params, ft.Results} {
				if fl == nil {
					continue
				}
				var out []*ast.Field
				for _, f := range fl.List {
					for range max(1, len(f.Names)) {
						out = append(out, &ast.Field{Type: f.Type})
					}
				}
				fl.List = out
			}
		}
		return true
	})
}

func recvBase(e ast.Expr) (name string, ptr bool) {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			ptr, e = true, t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.Name, ptr
		default:
			return "", ptr
		}
	}
}

func funcLines(fset *token.FileSet, d *ast.FuncDecl) []string {
	if !d.Name.IsExported() {
		return nil
	}
	name, kind := d.Name.Name, "func"
	if d.Recv != nil && len(d.Recv.List) == 1 {
		base, ptr := recvBase(d.Recv.List[0].Type)
		if !ast.IsExported(base) {
			return nil
		}
		if ptr {
			base = "*" + base
		}
		name, kind = base+"."+name, "method"
	}
	stripNames(d.Type)
	sig := &ast.FuncDecl{Name: ast.NewIdent(name), Type: d.Type}
	return []string{kind + strings.TrimPrefix(render(fset, sig), "func")}
}

func genLines(fset *token.FileSet, d *ast.GenDecl) []string {
	var out []string
	var lastType ast.Expr
	var lastVals []ast.Expr
	for i, s := range d.Specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			if s.Name.IsExported() {
				out = append(out, typeLines(fset, s)...)
			}
		case *ast.ValueSpec:
			if d.Tok == token.CONST {
				if s.Values != nil || s.Type != nil {
					lastType, lastVals = s.Type, s.Values
				}
			}
			for j, n := range s.Names {
				if !n.IsExported() {
					continue
				}
				if d.Tok == token.CONST {
					out = append(out, constLine(fset, n.Name, lastType, lastVals, i, j))
				} else {
					out = append(out, varLine(fset, n.Name, s, j))
				}
			}
		}
	}
	return out
}

func constLine(fset *token.FileSet, name string, typ ast.Expr, vals []ast.Expr, idx, j int) string {
	l := "const " + name
	if typ != nil {
		l += " " + render(fset, typ)
	}
	if j < len(vals) {
		l += " = " + render(fset, vals[j])
		usesIota := false
		ast.Inspect(vals[j], func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && id.Name == "iota" {
				usesIota = true
			}
			return true
		})
		if usesIota {
			l += " (iota=" + strconv.Itoa(idx) + ")"
		}
	}
	return l
}

// varLine records the declared type; without one it falls back to the type of
// a composite literal, and otherwise leaves the type out (no type-checking).
func varLine(fset *token.FileSet, name string, s *ast.ValueSpec, j int) string {
	l := "var " + name
	switch {
	case s.Type != nil:
		l += " " + render(fset, s.Type)
	case j < len(s.Values):
		e := s.Values[j]
		prefix := ""
		if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
			e, prefix = u.X, "*"
		}
		if cl, ok := e.(*ast.CompositeLit); ok && cl.Type != nil {
			l += " " + prefix + render(fset, cl.Type)
		}
	}
	return l
}

func typeLines(fset *token.FileSet, s *ast.TypeSpec) []string {
	head := "type " + s.Name.Name
	if s.TypeParams != nil {
		decl := &ast.FuncDecl{Name: s.Name, Type: &ast.FuncType{TypeParams: s.TypeParams, Params: &ast.FieldList{}}}
		head = "type " + strings.TrimSuffix(strings.TrimPrefix(render(fset, decl), "func "), "()")
	}
	if s.Assign.IsValid() {
		head += " ="
	}
	switch t := s.Type.(type) {
	case *ast.StructType:
		out := []string{head + " struct"}
		return append(out, memberLines(fset, s.Name.Name, t.Fields, false)...)
	case *ast.InterfaceType:
		stripNames(t)
		out := []string{head + " interface"}
		return append(out, memberLines(fset, s.Name.Name, t.Methods, true)...)
	default:
		stripNames(t)
		return []string{head + " " + render(fset, t)}
	}
}

func memberLines(fset *token.FileSet, owner string, fl *ast.FieldList, iface bool) []string {
	var out []string
	for _, f := range fl.List {
		stripNames(f.Type)
		typ := render(fset, f.Type)
		if len(f.Names) == 0 {
			// Embedded field, interface embed or type-set element.
			if iface || embeddedExported(f.Type) {
				out = append(out, "embed "+owner+" "+typ)
			}
			continue
		}
		for _, n := range f.Names {
			if !n.IsExported() {
				continue
			}
			if iface {
				out = append(out, "imethod "+owner+"."+n.Name+strings.TrimPrefix(typ, "func"))
				continue
			}
			l := "field " + owner + "." + n.Name + " " + typ
			if f.Tag != nil {
				l += " " + f.Tag.Value
			}
			out = append(out, l)
		}
	}
	return out
}

func embeddedExported(e ast.Expr) bool {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.SelectorExpr:
			return t.Sel.IsExported()
		case *ast.IndexExpr:
			e = t.X
		case *ast.IndexListExpr:
			e = t.X
		case *ast.Ident:
			return t.IsExported()
		default:
			return false
		}
	}
}

// Key identifies the declaration a line describes, ignoring its signature.
func Key(line string) string {
	if strings.HasPrefix(line, "embed ") {
		return line
	}
	kind, rest, _ := strings.Cut(line, " ")
	if i := strings.IndexAny(rest, "([ "); i >= 0 {
		rest = rest[:i]
	}
	return kind + " " + rest
}

// Break is one line of the old API that the new API removed or changed.
type Break struct {
	Key, Old, New string // New is empty when the symbol was removed.
}

func (b Break) String() string {
	if b.New == "" {
		return "removed: " + b.Old
	}
	return "changed: " + b.Old + "\n     to: " + b.New
}

// Breaks reports every line of old that is missing from cur or differs from
// the cur line with the same key. Additions are not breaks. Interface method
// additions and struct changes that break unkeyed literals are not detected.
func Breaks(old, cur []string) []Break {
	curByKey := map[string]string{}
	for _, l := range cur {
		curByKey[Key(l)] = l
	}
	var out []Break
	for _, l := range old {
		k := Key(l)
		n, ok := curByKey[k]
		switch {
		case !ok:
			out = append(out, Break{k, l, ""})
		case n != l:
			out = append(out, Break{k, l, n})
		}
	}
	return out
}

// Exceptions are accepted breaks: package -> key -> reason.
type Exceptions map[string]map[string]string

// ParseExceptions reads api/except.txt: `package | key | reason` per line,
// blank lines and `#` comments ignored. A missing reason is an error.
func ParseExceptions(text string) (Exceptions, error) {
	ex := Exceptions{}
	for i, l := range strings.Split(text, "\n") {
		l = strings.TrimSpace(l)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		parts := strings.SplitN(l, "|", 3)
		if len(parts) != 3 || strings.TrimSpace(parts[2]) == "" {
			return nil, fmt.Errorf("except.txt line %d: want `package | key | reason`, with a reason", i+1)
		}
		pkg, key := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if ex[pkg] == nil {
			ex[pkg] = map[string]string{}
		}
		ex[pkg][key] = strings.TrimSpace(parts[2])
	}
	return ex, nil
}

// Unexcused filters out the breaks listed for pkg.
func (e Exceptions) Unexcused(pkg string, bs []Break) []Break {
	var out []Break
	for _, b := range bs {
		if _, ok := e[pkg][b.Key]; !ok {
			out = append(out, b)
		}
	}
	return out
}

// Format renders lines as the content of api/<pkg>.txt.
func Format(pkg string, lines []string) string {
	return "# Exported API of github.com/Anastylosis/FSS/" + pkg + ". Generated: make api\n" +
		strings.Join(lines, "\n") + "\n"
}

// Parse extracts the API lines from a snapshot file's content.
func Parse(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		if l != "" && !strings.HasPrefix(l, "#") {
			out = append(out, l)
		}
	}
	return out
}
