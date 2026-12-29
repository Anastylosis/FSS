package fssrunner

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
)

func writeExe(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func noPath(string) (string, error) { return "", errors.New("not on PATH") }

func skipOnWindows(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("exec bits do not exist on Windows")
	}
}

func TestLocateOrder(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	explicit := filepath.Join(dir, "custom-fss")
	writeExe(t, explicit)
	exeDir := filepath.Join(dir, "app")
	if err := os.Mkdir(exeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	onPath := func(string) (string, error) { return "/usr/bin/fss", nil }

	if p, err := locate(explicit, exeDir, "linux", onPath, nil); err != nil || p != explicit {
		t.Fatalf("explicit: %q %v", p, err)
	}
	if p, err := locate("", exeDir, "linux", onPath, nil); err != nil || p != "/usr/bin/fss" {
		t.Fatalf("PATH: %q %v", p, err)
	}
	beside := filepath.Join(exeDir, "fss")
	writeExe(t, beside)
	if p, err := locate("", exeDir, "linux", onPath, nil); err != nil || p != beside {
		t.Fatalf("beside: %q %v", p, err)
	}
}

func TestLocateNotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := locate("", dir, "linux", noPath, nil)
	var nf *NotFoundError
	if !errors.As(err, &nf) || !errors.Is(err, ErrNotFound) || len(nf.Tried) != 2 {
		t.Fatalf("err = %v", err)
	}
	// A configured path that is gone is reported, not skipped.
	writeExe(t, filepath.Join(dir, "fss"))
	_, err = locate(filepath.Join(dir, "missing"), dir, "linux", func(string) (string, error) { return "/usr/bin/fss", nil }, nil)
	if !errors.As(err, &nf) || nf.Explicit == "" {
		t.Fatalf("err = %v", err)
	}
}

func TestLocateWindowsSuffix(t *testing.T) {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "fss.exe"))
	if p, err := locate(filepath.Join(dir, "fss"), "", "windows", noPath, nil); err != nil || p != filepath.Join(dir, "fss.exe") {
		t.Fatalf("explicit without .exe: %q %v", p, err)
	}
	if p, err := locate("", dir, "windows", noPath, nil); err != nil || p != filepath.Join(dir, "fss.exe") {
		t.Fatalf("beside: %q %v", p, err)
	}
}

func TestLocateRejectsNonExecutable(t *testing.T) {
	skipOnWindows(t)
	dir := t.TempDir()
	p := filepath.Join(dir, "fss")
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := locate("", dir, "linux", noPath, nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestLocateInstallDirs(t *testing.T) {
	skipOnWindows(t)
	first, second := t.TempDir(), t.TempDir()
	want := filepath.Join(second, "fss")
	writeExe(t, want)
	dirs := []string{first, second}
	if p, err := locate("", "", "darwin", noPath, dirs); err != nil || p != want {
		t.Fatalf("install folder: %q %v", p, err)
	}
	onPath := func(string) (string, error) { return "/usr/bin/fss", nil }
	if p, err := locate("", "", "darwin", onPath, dirs); err != nil || p != "/usr/bin/fss" {
		t.Fatalf("PATH comes first: %q %v", p, err)
	}
	var nf *NotFoundError
	if _, err := locate("", "", "darwin", noPath, dirs[:1]); !errors.As(err, &nf) || len(nf.Tried) != 2 {
		t.Fatalf("err = %v", err)
	}
}

func TestInstallDirsHaveHomebrew(t *testing.T) {
	if d := installDirs("darwin"); !slices.Contains(d, "/opt/homebrew/bin") || !slices.Contains(d, "/usr/local/bin") {
		t.Errorf("darwin: %v", d)
	}
	if d := installDirs("linux"); !slices.Contains(d, "/home/linuxbrew/.linuxbrew/bin") {
		t.Errorf("linux: %v", d)
	}
}
