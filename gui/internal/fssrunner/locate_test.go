package fssrunner

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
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

	if p, err := locate(explicit, exeDir, "linux", onPath); err != nil || p != explicit {
		t.Fatalf("explicit: %q %v", p, err)
	}
	if p, err := locate("", exeDir, "linux", onPath); err != nil || p != "/usr/bin/fss" {
		t.Fatalf("PATH: %q %v", p, err)
	}
	beside := filepath.Join(exeDir, "fss")
	writeExe(t, beside)
	if p, err := locate("", exeDir, "linux", onPath); err != nil || p != beside {
		t.Fatalf("beside: %q %v", p, err)
	}
}

func TestLocateNotFound(t *testing.T) {
	dir := t.TempDir()
	_, err := locate("", dir, "linux", noPath)
	var nf *NotFoundError
	if !errors.As(err, &nf) || !errors.Is(err, ErrNotFound) || len(nf.Tried) != 2 {
		t.Fatalf("err = %v", err)
	}
	// A configured path that is gone is reported, not skipped.
	writeExe(t, filepath.Join(dir, "fss"))
	_, err = locate(filepath.Join(dir, "missing"), dir, "linux", func(string) (string, error) { return "/usr/bin/fss", nil })
	if !errors.As(err, &nf) || nf.Explicit == "" {
		t.Fatalf("err = %v", err)
	}
}

func TestLocateWindowsSuffix(t *testing.T) {
	dir := t.TempDir()
	writeExe(t, filepath.Join(dir, "fss.exe"))
	if p, err := locate(filepath.Join(dir, "fss"), "", "windows", noPath); err != nil || p != filepath.Join(dir, "fss.exe") {
		t.Fatalf("explicit without .exe: %q %v", p, err)
	}
	if p, err := locate("", dir, "windows", noPath); err != nil || p != filepath.Join(dir, "fss.exe") {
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
	if _, err := locate("", dir, "linux", noPath); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}
