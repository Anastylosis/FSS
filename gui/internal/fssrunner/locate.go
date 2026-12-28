package fssrunner

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrNotFound matches any *NotFoundError via errors.Is.
var ErrNotFound = errors.New("fss executable not found")

type NotFoundError struct {
	Explicit string
	Tried    []string
}

func (e *NotFoundError) Error() string {
	if e.Explicit != "" {
		return "fss not found at the configured path " + e.Explicit
	}
	return "fss not found next to the app or on PATH (tried " + strings.Join(e.Tried, ", ") + ")"
}

func (e *NotFoundError) Is(target error) bool { return target == ErrNotFound }

// Locate finds fss: the explicit setting, else next to the running
// executable, else PATH. A set but missing explicit path is an error rather
// than a fallback, so a stale setting is not silently ignored.
func Locate(explicit string) (string, error) {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	return locate(explicit, exeDir, runtime.GOOS, exec.LookPath)
}

func locate(explicit, exeDir, goos string, lookPath func(string) (string, error)) (string, error) {
	name := "fss"
	if goos == "windows" {
		name = "fss.exe"
	}
	if explicit != "" {
		cands := []string{explicit}
		if goos == "windows" && !strings.EqualFold(filepath.Ext(explicit), ".exe") {
			cands = append(cands, explicit+".exe")
		}
		for _, c := range cands {
			if isExecutable(c, goos) {
				return c, nil
			}
		}
		return "", &NotFoundError{Explicit: explicit, Tried: cands}
	}
	var tried []string
	if exeDir != "" {
		p := filepath.Join(exeDir, name)
		tried = append(tried, p)
		if isExecutable(p, goos) {
			return p, nil
		}
	}
	tried = append(tried, "PATH")
	if p, err := lookPath("fss"); err == nil {
		return p, nil
	}
	return "", &NotFoundError{Tried: tried}
}

func isExecutable(p, goos string) bool {
	fi, err := os.Stat(p)
	if err != nil || !fi.Mode().IsRegular() {
		return false
	}
	return goos == "windows" || fi.Mode().Perm()&0o111 != 0
}
