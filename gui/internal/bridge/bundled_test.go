package bridge

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func writeFile(t *testing.T, p, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestResolveBundledInPlace(t *testing.T) {
	for _, tc := range []struct{ goos, name string }{{"linux", "fss"}, {"windows", "fss.exe"}, {"darwin", "fss"}} {
		t.Run(tc.goos, func(t *testing.T) {
			dir := t.TempDir()
			exe := filepath.Join(dir, "fss-gui")
			writeFile(t, filepath.Join(dir, tc.name), "bin", 0o755)
			support := t.TempDir()
			p, found, err := ResolveBundled(tc.goos, exe, support)
			if err != nil || !found || p != filepath.Join(dir, tc.name) {
				t.Errorf("got %q %v %v", p, found, err)
			}
			if entries, _ := os.ReadDir(support); len(entries) != 0 {
				t.Errorf("outside a .app nothing is copied, found %v", entries)
			}
		})
	}
}

func TestResolveBundledNothingBundled(t *testing.T) {
	_, found, err := ResolveBundled("linux", filepath.Join(t.TempDir(), "fss-gui"), t.TempDir())
	if found || err != nil {
		t.Errorf("found=%v err=%v", found, err)
	}
	if _, found, _ := ResolveBundled("linux", "", ""); found {
		t.Error("empty exe path")
	}
}

func macBundle(t *testing.T) (exe, bundled string) {
	t.Helper()
	macos := filepath.Join(t.TempDir(), "FSS.app", "Contents", "MacOS")
	writeFile(t, filepath.Join(macos, "fss-gui"), "gui", 0o755)
	bundled = filepath.Join(macos, "fss")
	writeFile(t, bundled, "bundled", 0o755)
	return filepath.Join(macos, "fss-gui"), bundled
}

func TestResolveBundledMacCopiesOnce(t *testing.T) {
	exe, bundled := macBundle(t)
	support := t.TempDir()
	dest := filepath.Join(support, "FSS", "bin", "fss")

	p, found, err := ResolveBundled("darwin", exe, support)
	if err != nil || !found || p != dest {
		t.Fatalf("got %q %v %v", p, found, err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "bundled" {
		t.Errorf("copy = %q", b)
	}
	if fi, _ := os.Stat(dest); runtime.GOOS != "windows" && fi.Mode().Perm()&0o111 == 0 {
		t.Errorf("copy is not executable: %v", fi.Mode())
	}
	if entries, _ := os.ReadDir(filepath.Dir(dest)); len(entries) != 1 {
		t.Errorf("temp file left behind: %v", entries)
	}

	// A user-updated copy, and a changed bundle, must not be overwritten.
	writeFile(t, dest, "user-updated", 0o755)
	writeFile(t, bundled, "newer bundle", 0o755)
	later := time.Now().Add(time.Hour)
	_ = os.Chtimes(bundled, later, later)
	p, _, err = ResolveBundled("darwin", exe, support)
	if err != nil || p != dest {
		t.Fatalf("second run: %q %v", p, err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "user-updated" {
		t.Errorf("copy was overwritten: %q", b)
	}
}

func TestResolveBundledMacCopyFailureFallsBackInPlace(t *testing.T) {
	exe, bundled := macBundle(t)
	blocker := filepath.Join(t.TempDir(), "support")
	writeFile(t, blocker, "a file where a directory must go", 0o644)
	p, found, err := ResolveBundled("darwin", exe, blocker)
	if err == nil || !found || p != bundled {
		t.Errorf("got %q %v %v", p, found, err)
	}
}

func TestInsideAppBundle(t *testing.T) {
	for p, want := range map[string]bool{
		"/Applications/FSS.app/Contents/MacOS/fss-gui": true,
		"/Applications/FSS.APP/Contents/MacOS/fss-gui": true,
		"/Applications/FSS/Contents/MacOS/fss-gui":     false,
		"/Applications/FSS.app/Contents/fss-gui":       false,
		"/usr/local/bin/fss-gui":                       false,
	} {
		if got := insideAppBundle(filepath.FromSlash(p)); got != want {
			t.Errorf("%s = %v", p, got)
		}
	}
}
