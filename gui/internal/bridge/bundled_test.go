package bridge

import (
	"context"
	"fmt"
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

func versionsFrom(m map[string]string) func(string) (string, error) {
	return func(p string) (string, error) {
		v, ok := m[p]
		if !ok {
			return "", os.ErrNotExist
		}
		return v, nil
	}
}

func TestResolveBundledMacRefreshesOnlyToANewerRelease(t *testing.T) {
	for _, tc := range []struct {
		name, bundledV, destV string
		want                  string
	}{
		{"newer bundle replaces an old copy", "v1.40.0", "v1.37.0", "bundled"},
		{"a copy the user updated is kept", "v1.40.0", "v1.41.0", "user-copy"},
		{"same version is kept", "v1.40.0", "v1.40.0", "user-copy"},
		{"a development copy is kept", "v1.40.0", "dev", "user-copy"},
		{"a development bundle is not used", "dev", "v1.37.0", "user-copy"},
		{"a copy that cannot run is replaced", "v1.40.0", "", "bundled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exe, bundled := macBundle(t)
			support := t.TempDir()
			dest := filepath.Join(support, "FSS", "bin", "fss")
			writeFile(t, dest, "user-copy", 0o755)
			probe := map[string]string{bundled: tc.bundledV}
			if tc.destV != "" {
				probe[dest] = tc.destV
			}
			p, found, err := ResolveBundledWith("darwin", exe, support, versionsFrom(probe))
			if err != nil || !found || p != dest {
				t.Fatalf("got %q %v %v", p, found, err)
			}
			if b, _ := os.ReadFile(dest); string(b) != tc.want {
				t.Errorf("copy = %q, want %q", b, tc.want)
			}
			if entries, _ := os.ReadDir(filepath.Dir(dest)); len(entries) != 1 {
				t.Errorf("temp file left behind: %v", entries)
			}
		})
	}
}

func TestResolveBundledMacProbesEachPairOnce(t *testing.T) {
	exe, bundled := macBundle(t)
	support := t.TempDir()
	dest := filepath.Join(support, "FSS", "bin", "fss")
	writeFile(t, dest, "user-copy", 0o755)
	n := 0
	probe := func(p string) (string, error) {
		n++
		return map[string]string{bundled: "v1.40.0", dest: "v1.41.0"}[p], nil
	}
	for i := 0; i < 3; i++ {
		if _, _, err := ResolveBundledWith("darwin", exe, support, probe); err != nil {
			t.Fatal(err)
		}
	}
	if n != 2 {
		t.Errorf("probed %d times, want 2", n)
	}
}

func TestResolveBundledMacBrokenCopyReplacedAndProbedOncePerPair(t *testing.T) {
	exe, bundled := macBundle(t)
	support := t.TempDir()
	dest := filepath.Join(support, "FSS", "bin", "fss")
	writeFile(t, dest, "", 0o755)
	n := 0
	probe := func(p string) (string, error) {
		n++
		if p == bundled {
			return "v1.40.0", nil
		}
		if b, _ := os.ReadFile(p); len(b) == 0 {
			return "", os.ErrInvalid
		}
		return "v1.40.0", nil
	}
	for i := 0; i < 3; i++ {
		if _, _, err := ResolveBundledWith("darwin", exe, support, probe); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(dest); string(b) != "bundled" {
		t.Errorf("copy = %q, want the bundled one", b)
	}
	// Two probes for the broken pair, two for the replaced one.
	if n != 4 {
		t.Errorf("probed %d times, want 4", n)
	}
}

func TestResolveBundledMacBrokenBundleLeavesTheCopyAndProbesOnce(t *testing.T) {
	exe, _ := macBundle(t)
	support := t.TempDir()
	dest := filepath.Join(support, "FSS", "bin", "fss")
	writeFile(t, dest, "user-copy", 0o755)
	n := 0
	probe := func(p string) (string, error) {
		n++
		return "", os.ErrInvalid
	}
	for i := 0; i < 3; i++ {
		if _, _, err := ResolveBundledWith("darwin", exe, support, probe); err != nil {
			t.Fatal(err)
		}
	}
	if b, _ := os.ReadFile(dest); string(b) != "user-copy" {
		t.Errorf("copy = %q", b)
	}
	if n != 1 {
		t.Errorf("probed %d times, want 1", n)
	}
}

func TestResolveBundledMacTimedOutProbeKeepsTheCopy(t *testing.T) {
	exe, bundled := macBundle(t)
	support := t.TempDir()
	dest := filepath.Join(support, "FSS", "bin", "fss")
	writeFile(t, dest, "user-newer", 0o755)
	probe := func(p string) (string, error) {
		if p == bundled {
			return "v1.40.0", nil
		}
		return "", fmt.Errorf("fss version --offline: %w", context.DeadlineExceeded)
	}
	if _, _, err := ResolveBundledWith("darwin", exe, support, probe); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != "user-newer" {
		t.Errorf("copy = %q, want it untouched", b)
	}
}

func TestResolveBundledMacStillFailingCopyReplacedOnce(t *testing.T) {
	exe, bundled := macBundle(t)
	support := t.TempDir()
	dest := filepath.Join(support, "FSS", "bin", "fss")
	writeFile(t, dest, "broken", 0o755)
	probes, copies := 0, 0
	probe := func(p string) (string, error) {
		probes++
		if p == bundled {
			return "v1.40.0", nil
		}
		return "", os.ErrInvalid
	}
	var mtime time.Time
	for i := 0; i < 5; i++ {
		if _, _, err := ResolveBundledWith("darwin", exe, support, probe); err != nil {
			t.Fatal(err)
		}
		if fi, _ := os.Stat(dest); !fi.ModTime().Equal(mtime) {
			mtime = fi.ModTime()
			copies++
		}
		time.Sleep(5 * time.Millisecond)
	}
	if copies != 1 {
		t.Errorf("copied %d times over 5 calls, want 1", copies)
	}
	if b, _ := os.ReadFile(dest); string(b) != "bundled" {
		t.Errorf("copy = %q, want the bundled one", b)
	}
	if probes > 4 {
		t.Errorf("probed %d times, want at most 4", probes)
	}
}
