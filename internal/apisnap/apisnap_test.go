package apisnap

import (
	"os"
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
		"func Go[C any](context.Context, Crawl[C], ...string) (int, error)",
		"imethod Doer.Do(context.Context, int) error",
		"method *Crawl.Run(int)",
		"method Base.Val()",
		"type Base struct",
		"type Crawl[C any] struct",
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
		"func Go[C any](int) error":      "func Go",
		"method *Crawl.Run(int)":         "method *Crawl.Run",
		"type Crawl[C any] struct":       "type Crawl",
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
