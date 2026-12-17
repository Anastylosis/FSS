package apisnap

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// repoRoot is the module root, as seen from this package's test directory.
const repoRoot = "../.."

func snapPath(root, pkg string) string {
	return filepath.Join(root, "api", strings.ReplaceAll(pkg, "/", "_")+".txt")
}

// checkSnapshots compares api/<pkg>.txt under root with the packages' source.
func checkSnapshots(root string, pkgs []string) (diffs []string, regen map[string]string, err error) {
	regen = map[string]string{}
	for _, pkg := range pkgs {
		lines, err := Snapshot(filepath.Join(root, filepath.FromSlash(pkg)))
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", pkg, err)
		}
		want := Format(pkg, lines)
		regen[pkg] = want
		got, err := os.ReadFile(snapPath(root, pkg))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, err
		}
		if d := lineDiff(strings.ReplaceAll(string(got), "\r\n", "\n"), want); d != "" {
			diffs = append(diffs, "package "+pkg+":\n"+d)
		}
	}
	return diffs, regen, nil
}

func lineDiff(have, want string) string {
	if have == want {
		return ""
	}
	set := func(s string) map[string]bool {
		m := map[string]bool{}
		for _, l := range strings.Split(s, "\n") {
			m[l] = true
		}
		return m
	}
	hs, ws := set(have), set(want)
	var b strings.Builder
	for _, l := range strings.Split(have, "\n") {
		if l != "" && !ws[l] {
			b.WriteString("  - " + l + "\n")
		}
	}
	for _, l := range strings.Split(want, "\n") {
		if l != "" && !hs[l] {
			b.WriteString("  + " + l + "\n")
		}
	}
	return b.String()
}

func TestAPISnapshot(t *testing.T) {
	diffs, regen, err := checkSnapshots(repoRoot, Packages)
	if err != nil {
		t.Fatal(err)
	}
	if len(diffs) == 0 {
		return
	}
	if os.Getenv("FSS_API_WRITE") != "" {
		for pkg, text := range regen {
			if err := os.WriteFile(snapPath(repoRoot, pkg), []byte(text), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		t.Errorf("api snapshots regenerated; review the diff, commit it, and re-run")
		return
	}
	t.Errorf("the public API differs from api/*.txt (- snapshot, + code):\n%s\n"+
		"If the change is intended run `make api` and commit the result;\n"+
		"a removal or signature change also needs a line in api/except.txt (see CONTRIBUTING.md, API stability).",
		strings.Join(diffs, "\n"))
}

// TestAPICompat compares the working tree with the public API at the git ref
// in FSS_API_BASE (make api-compat passes the last release tag).
func TestAPICompat(t *testing.T) {
	ref := os.Getenv("FSS_API_BASE")
	if ref == "" {
		t.Skip("FSS_API_BASE not set (make api-compat sets it to the last release tag)")
	}
	text, err := os.ReadFile(filepath.Join(repoRoot, "api", "except.txt"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	ex, err := ParseExceptions(string(text))
	if err != nil {
		t.Fatal(err)
	}
	var report []string
	for _, pkg := range Packages {
		base, ok := snapshotAt(t, ref, pkg)
		if !ok {
			continue
		}
		cur, err := Snapshot(filepath.Join(repoRoot, filepath.FromSlash(pkg)))
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range ex.Unexcused(pkg, Breaks(base, cur)) {
			report = append(report, pkg+": "+b.String())
		}
	}
	if len(report) > 0 {
		t.Errorf("changes since %s that break importers:\n  %s\n\n"+
			"Restore the old API, or list the key (`package | key | reason`) in api/except.txt.",
			ref, strings.Join(report, "\n  "))
	}
}

// snapshotAt extracts pkg's top-level files at ref with `git archive` and
// snapshots them. ok is false when the package did not exist at ref.
func snapshotAt(t *testing.T, ref, pkg string) (lines []string, ok bool) {
	t.Helper()
	if exec.Command("git", "-C", repoRoot, "cat-file", "-e", ref+":"+pkg).Run() != nil {
		return nil, false
	}
	out, err := exec.Command("git", "-C", repoRoot, "archive", "--format=tar", ref, pkg).Output()
	if err != nil {
		t.Fatalf("git archive %s %s: %v", ref, pkg, err)
	}
	dir := t.TempDir()
	tr := tar.NewReader(bytes.NewReader(out))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		rel := strings.TrimPrefix(h.Name, pkg+"/")
		if h.Typeflag != tar.TypeReg || strings.Contains(rel, "/") || !strings.HasSuffix(rel, ".go") {
			continue
		}
		data, _ := io.ReadAll(tr)
		if err := os.WriteFile(filepath.Join(dir, rel), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	lines, err = Snapshot(dir)
	if err != nil {
		t.Fatalf("%s at %s: %v", pkg, ref, err)
	}
	return lines, true
}
