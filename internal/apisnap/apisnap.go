// Package apisnap renders the exported API of FSS's public packages as sorted
// text lines, and compares two renderings for importer-breaking changes.
//
// It works on syntax only (go/parser), so it needs no network, no module
// dependency and no compiling of the packages it describes.
//
// Lines are normalised so that formatting and naming choices do not read as
// API changes: signatures print on one line without source positions,
// parameter names are dropped, and type parameters are renamed T1, T2, ... in
// declaration order (also in the fields and methods of a generic type).
//
// Breaks ignores a change of an untyped or typed constant's value alone (name
// and type unchanged): it does not break an importer's build. The value stays
// in the snapshot line so a review sees it.
//
// What a syntax-only snapshot cannot see, and so neither the snapshot test nor
// Breaks reports:
//   - fields and methods promoted from an unexported embedded type;
//   - exported members of an unexported type returned by an exported func;
//   - files excluded by build constraints for other GOOS (linux/amd64 only);
//   - an interface gaining a method (breaks implementers, not callers).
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
				lines = append(lines, funcLines(d)...)
			case *ast.GenDecl:
				lines = append(lines, genLines(d)...)
			}
		}
	}
	sort.Strings(lines)
	return lines, nil
}

func render(n any) string {
	var b bytes.Buffer
	cfg := printer.Config{Mode: printer.UseSpaces, Tabwidth: 8}
	// An empty file set drops positions, so line wrapping and trailing commas
	// of the source do not reach the output.
	if err := cfg.Fprint(&b, token.NewFileSet(), n); err != nil {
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

// canonTypeParams renames the type parameters declared in names (in order) to
// T1, T2, ... everywhere they are used as types under nodes, including the
// declaring list itself.
func canonTypeParams(names []*ast.Ident, nodes ...ast.Node) {
	m := map[string]string{}
	for i, id := range names {
		if id.Name != "_" {
			m[id.Name] = "T" + strconv.Itoa(i+1)
		}
	}
	if len(m) == 0 {
		return
	}
	var rename func(n ast.Node) bool
	rename = func(n ast.Node) bool {
		switch t := n.(type) {
		case *ast.Ident:
			if v, ok := m[t.Name]; ok {
				t.Name = v
			}
		case *ast.SelectorExpr:
			ast.Inspect(t.X, rename)
			return false
		case *ast.Field:
			// Names are field, method or parameter names; type parameter
			// declarations are renamed through names below.
			if t.Type != nil {
				ast.Inspect(t.Type, rename)
			}
			return false
		}
		return true
	}
	for _, n := range nodes {
		ast.Inspect(n, rename)
	}
	for _, id := range names {
		if v, ok := m[id.Name]; ok {
			id.Name = v
		}
	}
}

func typeParamNames(fl *ast.FieldList) []*ast.Ident {
	if fl == nil {
		return nil
	}
	var out []*ast.Ident
	for _, f := range fl.List {
		out = append(out, f.Names...)
	}
	return out
}

// recvTypeParams returns the type parameter identifiers of a method receiver
// such as *Set[K, V].
func recvTypeParams(e ast.Expr) []*ast.Ident {
	for {
		switch t := e.(type) {
		case *ast.StarExpr:
			e = t.X
		case *ast.ParenExpr:
			e = t.X
		case *ast.IndexExpr:
			id, _ := t.Index.(*ast.Ident)
			return []*ast.Ident{id}
		case *ast.IndexListExpr:
			out := make([]*ast.Ident, len(t.Indices))
			for i, x := range t.Indices {
				out[i], _ = x.(*ast.Ident)
			}
			return out
		default:
			return nil
		}
	}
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

func funcLines(d *ast.FuncDecl) []string {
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
	if tp := typeParamNames(d.Type.TypeParams); len(tp) > 0 {
		canonTypeParams(tp, d.Type)
	} else if d.Recv != nil && len(d.Recv.List) == 1 {
		canonTypeParams(nonNil(recvTypeParams(d.Recv.List[0].Type)), d.Type)
	}
	stripNames(d.Type)
	sig := &ast.FuncDecl{Name: ast.NewIdent(name), Type: d.Type}
	return []string{kind + strings.TrimPrefix(render(sig), "func")}
}

func nonNil(ids []*ast.Ident) []*ast.Ident {
	out := make([]*ast.Ident, len(ids))
	for i, id := range ids {
		if id == nil {
			id = ast.NewIdent("_")
		}
		out[i] = id
	}
	return out
}

func genLines(d *ast.GenDecl) []string {
	var out []string
	var lastType ast.Expr
	var lastVals []ast.Expr
	for i, s := range d.Specs {
		switch s := s.(type) {
		case *ast.TypeSpec:
			if s.Name.IsExported() {
				out = append(out, typeLines(s)...)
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
					out = append(out, constLine(n.Name, lastType, lastVals, i, j))
				} else {
					out = append(out, varLine(n.Name, s, j))
				}
			}
		}
	}
	return out
}

func constLine(name string, typ ast.Expr, vals []ast.Expr, idx, j int) string {
	l := "const " + name
	if typ != nil {
		l += " " + render(typ)
	}
	if j < len(vals) {
		l += " = " + render(vals[j])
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
func varLine(name string, s *ast.ValueSpec, j int) string {
	l := "var " + name
	switch {
	case s.Type != nil:
		l += " " + render(s.Type)
	case j < len(s.Values):
		e := s.Values[j]
		prefix := ""
		if u, ok := e.(*ast.UnaryExpr); ok && u.Op == token.AND {
			e, prefix = u.X, "*"
		}
		if cl, ok := e.(*ast.CompositeLit); ok && cl.Type != nil {
			l += " " + prefix + render(cl.Type)
		}
	}
	return l
}

func typeLines(s *ast.TypeSpec) []string {
	head := "type " + s.Name.Name
	if s.TypeParams != nil {
		canonTypeParams(typeParamNames(s.TypeParams), s.TypeParams, s.Type)
		decl := &ast.FuncDecl{Name: s.Name, Type: &ast.FuncType{TypeParams: s.TypeParams, Params: &ast.FieldList{}}}
		head = "type " + strings.TrimSuffix(strings.TrimPrefix(render(decl), "func "), "()")
	}
	if s.Assign.IsValid() {
		head += " ="
	}
	switch t := s.Type.(type) {
	case *ast.StructType:
		out := []string{head + " struct"}
		return append(out, memberLines(s.Name.Name, t.Fields, false)...)
	case *ast.InterfaceType:
		stripNames(t)
		out := []string{head + " interface"}
		return append(out, memberLines(s.Name.Name, t.Methods, true)...)
	default:
		stripNames(t)
		return []string{head + " " + render(t)}
	}
}

func memberLines(owner string, fl *ast.FieldList, iface bool) []string {
	var out []string
	for _, f := range fl.List {
		stripNames(f.Type)
		typ := render(f.Type)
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
// the cur line with the same key. Additions are not breaks, nor is a changed
// constant value. See the package comment for what is not detected.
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
		case n != l && constHead(n) != "" && constHead(n) == constHead(l):
			// Only the value of a constant changed.
		case n != l:
			out = append(out, Break{k, l, n})
		}
	}
	return out
}

// constHead is a const line without its value, or "" for any other line.
func constHead(line string) string {
	if !strings.HasPrefix(line, "const ") {
		return ""
	}
	head, _, _ := strings.Cut(line, " = ")
	return head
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
