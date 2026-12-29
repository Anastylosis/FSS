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
	return "fss not found on this computer (tried " + strings.Join(e.Tried, ", ") + ")"
}

func (e *NotFoundError) Is(target error) bool { return target == ErrNotFound }

// Locate finds fss: the explicit setting, else next to the running
// executable, else an installed one (see LocateInstalled). A set but missing explicit path is an error rather
// than a fallback, so a stale setting is not silently ignored.
func Locate(explicit string) (string, error) {
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	return locate(explicit, exeDir, runtime.GOOS, exec.LookPath, installDirs(runtime.GOOS))
}

// LocateInstalled finds an fss installed on this computer, ignoring one that
// sits next to the app: PATH, else the usual install folders.
func LocateInstalled() (string, error) {
	return locate("", "", runtime.GOOS, exec.LookPath, installDirs(runtime.GOOS))
}

// installDirs are the folders package managers and docs/install.md use. An app
// started from a desktop does not get the shell's PATH (on macOS never), so
// PATH alone would miss a Homebrew fss.
func installDirs(goos string) []string {
	var dirs []string
	switch goos {
	case "darwin":
		dirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}
	case "linux":
		dirs = []string{"/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin"}
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return dirs
	}
	if goos == "windows" {
		return append(dirs, filepath.Join(home, "bin"), filepath.Join(home, "go", "bin"))
	}
	return append(dirs, filepath.Join(home, ".local", "bin"), filepath.Join(home, "go", "bin"))
}

func fssName(goos string) string {
	if goos == "windows" {
		return "fss.exe"
	}
	return "fss"
}

func locate(explicit, exeDir, goos string, lookPath func(string) (string, error), dirs []string) (string, error) {
	name := fssName(goos)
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
	for _, d := range dirs {
		p := filepath.Join(d, name)
		tried = append(tried, p)
		if isExecutable(p, goos) {
			return p, nil
		}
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
