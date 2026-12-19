package apisnap

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixture = `package p

import "context"

type Crawl[C any] struct {
	Name   string ` + "`json:\"name\"`" + `
	hidden int
	Fn     func(a, b int) error
	*Base
}

type Base struct{}

type Doer interface {
	Do(ctx context.Context, n int) error
	Embedded
	private()
}

type Mode int

const (
	A Mode = iota
	B
	c
)

const Pi = 3

var ErrX = errorsNew()
var Table = []string{"a"}
var Ptr = &Base{}

func Go[C any](ctx context.Context, cfg Crawl[C], more ...string) (int, error) { return 0, nil }
func (c *Crawl[C]) Run(x int)                                                   {}
func (Base) Val()                                                               {}
func hidden()                                                                   {}

type un struct{}

func (un) Exported() {}
`

func writePkg(t *testing.T, dir, src string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "p.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotFormat(t *testing.T) {
	dir := t.TempDir()
	writePkg(t, dir, fixture)
	got, err := Snapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"const A Mode = iota (iota=0)",
		"const B Mode = iota (iota=1)",
		"const Pi = 3",
		"embed Crawl *Base",
		"embed Doer Embedded",
		"field Crawl.Fn func(int, int) error",
		"field Crawl.Name string `json:\"name\"`",
		"func Go[T1 any](context.Context, Crawl[T1], ...string) (int, error)",
		"imethod Doer.Do(context.Context, int) error",
		"method *Crawl.Run(int)",
		"method Base.Val()",
		"type Base struct",
		"type Crawl[T1 any] struct",
		"type Doer interface",
		"type Mode int",
		"var ErrX",
		"var Ptr *Base",
		"var Table []string",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestKey(t *testing.T) {
	for line, want := range map[string]string{
		"func Go[T1 any](int) error":     "func Go",
		"method *Crawl.Run(int)":         "method *Crawl.Run",
		"type Crawl[T1 any] struct":      "type Crawl",
		"field Crawl.Fn func(int) error": "field Crawl.Fn",
		"const A Mode = iota (iota=0)":   "const A",
		"var Ptr *Base":                  "var Ptr",
		"embed Doer Embedded":            "embed Doer Embedded",
		"imethod Doer.Do(int) error":     "imethod Doer.Do",
		"type Alias = other.Thing":       "type Alias",
	} {
		if got := Key(line); got != want {
			t.Errorf("Key(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestBreaks(t *testing.T) {
	old := []string{"func A(int)", "func B()", "field T.X int", "type T struct"}
	cur := []string{"func A(string)", "field T.X int", "type T struct", "func New()"}
	bs := Breaks(old, cur)
	if len(bs) != 2 || bs[0].Key != "func A" || bs[0].New != "func A(string)" || bs[1].Key != "func B" || bs[1].New != "" {
		t.Fatalf("Breaks = %+v", bs)
	}
	ex, err := ParseExceptions("# c\n\npkg | func A | renamed in 2.0\n")
	if err != nil {
		t.Fatal(err)
	}
	left := ex.Unexcused("pkg", bs)
	if len(left) != 1 || left[0].Key != "func B" {
		t.Errorf("Unexcused = %+v", left)
	}
	if len(ex.Unexcused("other", bs)) != 2 {
		t.Error("an exception must not apply to another package")
	}
	if _, err := ParseExceptions("pkg | func A |  "); err == nil {
		t.Error("an exception without a reason must be rejected")
	}
}

func TestCheckSnapshotsDetectsDrift(t *testing.T) {
	root := t.TempDir()
	writePkg(t, filepath.Join(root, "p"), fixture)
	if err := os.MkdirAll(filepath.Join(root, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	diffs, regen, err := checkSnapshots(root, []string{"p"})
	if err != nil || len(diffs) != 1 {
		t.Fatalf("a missing snapshot must differ: %v %v", diffs, err)
	}
	if err := os.WriteFile(snapPath(root, "p"), []byte(regen["p"]), 0o644); err != nil {
		t.Fatal(err)
	}
	if diffs, _, _ := checkSnapshots(root, []string{"p"}); len(diffs) != 0 {
		t.Fatalf("fresh snapshot differs: %v", diffs)
	}
	writePkg(t, filepath.Join(root, "p"), fixture+"\nfunc Extra() {}\n")
	diffs, _, _ = checkSnapshots(root, []string{"p"})
	if len(diffs) != 1 || !strings.Contains(diffs[0], "+ func Extra()") {
		t.Fatalf("drift not reported: %v", diffs)
	}
}

func snap(t *testing.T, src string) []string {
	t.Helper()
	dir := t.TempDir()
	writePkg(t, dir, src)
	got, err := Snapshot(dir)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSnapshotIgnoresWrappingAndTypeParamNames(t *testing.T) {
	a := snap(t, `package p
type Set[T comparable] struct {
	Items map[T]bool
	Fn    func(x T) T
}
func (s *Set[T]) Add(v T) {}
func G[T any](x T) T { return x }
func H[K comparable, V any](m map[K]V) []V { return nil }
func Wrap(a int, b string) error { return nil }
`)
	b := snap(t, `package p
type Set[K comparable] struct {
	Items map[K]bool
	Fn    func(y K) K
}
func (s *Set[E]) Add(v E) {}
func G[U any](
	x U,
) U { return x }
func H[A comparable, B any](m map[A]B) []B { return nil }
func Wrap(
	a int,
	b string,
) error { return nil }
`)
	if !slices.Equal(a, b) {
		t.Errorf("a:\n%s\nb:\n%s", strings.Join(a, "\n"), strings.Join(b, "\n"))
	}
	for _, want := range []string{"func G[T1 any](T1) T1", "func H[T1 comparable, T2 any](map[T1]T2) []T2", "method *Set.Add(T1)", "field Set.Items map[T1]bool", "func Wrap(int, string) error"} {
		if !slices.Contains(a, want) {
			t.Errorf("missing %q in\n%s", want, strings.Join(a, "\n"))
		}
	}
	if c := snap(t, "package p\nfunc G[T any](x T, y int) T { return x }\n"); slices.Equal(c, snap(t, "package p\nfunc G[T any](x T) T { return x }\n")) {
		t.Error("a real signature change must still differ")
	}
}

func TestBreaksIgnoresConstValueChange(t *testing.T) {
	old := snap(t, "package p\ntype M int\nconst Version = \"1.0\"\nconst N M = 1\nconst K = 1\n")
	cur := snap(t, "package p\ntype M int\nconst Version = \"1.1\"\nconst N M = 2\nconst K = 1\n")
	if bs := Breaks(old, cur); len(bs) != 0 {
		t.Errorf("value-only change reported: %+v", bs)
	}
	typed := snap(t, "package p\ntype M int\ntype L int\nconst Version = \"1.0\"\nconst N L = 1\nconst K = 1\n")
	if bs := Breaks(old, typed); len(bs) != 1 || bs[0].Key != "const N" {
		t.Errorf("type change must break: %+v", bs)
	}
	if bs := Breaks(old, nil); len(bs) != len(old) {
		t.Errorf("removal must break: %+v", bs)
	}
}

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", "-c", "tag.gpgsign=false"}, args...)
	if out, err := exec.Command("git", full...).CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestAPICompatRefHandling(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	root := t.TempDir()
	writePkg(t, filepath.Join(root, "p"), "package p\nfunc Old() {}\n")
	gitIn(t, root, "init", "-q")
	gitIn(t, root, "add", ".")
	gitIn(t, root, "commit", "-q", "-m", "x")
	gitIn(t, root, "tag", "v1.0.0")
	writePkg(t, filepath.Join(root, "p"), "package p\nfunc New() {}\n")
	writePkg(t, filepath.Join(root, "q"), "package q\nfunc Fresh() {}\n")
	ex := Exceptions{}

	for _, ref := range []string{"v1.0.O", "HEAD~5", ""} {
		if _, _, err := apiCompat(root, ref, []string{"p"}, ex); err == nil {
			t.Errorf("ref %q must fail, not pass", ref)
		}
	}
	bare := t.TempDir()
	writePkg(t, filepath.Join(bare, "p"), "package p\n")
	if _, _, err := apiCompat(bare, "v1.0.0", []string{"p"}, ex); err == nil {
		t.Error("a tree without .git must fail")
	}

	report, compared, err := apiCompat(root, "v1.0.0", []string{"q", "p"}, ex)
	if err != nil || !slices.Equal(compared, []string{"p"}) || len(report) != 1 || !strings.Contains(report[0], "func Old") {
		t.Errorf("report=%v compared=%v err=%v", report, compared, err)
	}
	if _, _, err := apiCompat(root, "v1.0.0", []string{"q"}, ex); err == nil {
		t.Error("comparing no package must fail")
	}
}
