package bridge

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func fssName(goos string) string {
	if goos == "windows" {
		return "fss.exe"
	}
	return "fss"
}

// insideAppBundle reports whether exePath is <name>.app/Contents/MacOS/<exe>.
func insideAppBundle(exePath string) bool {
	macos := filepath.Dir(exePath)
	contents := filepath.Dir(macos)
	return filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" &&
		strings.EqualFold(filepath.Ext(filepath.Dir(contents)), ".app")
}

// ResolveBundled finds the fss shipped beside the app. On macOS inside a .app
// it copies that fss to <supportDir>/FSS/bin and returns the copy, so
// self-update never rewrites the signed bundle. An existing copy is replaced
// when the bundled fss is a newer release (judged by `fss version
// --offline` of both) or the copy cannot run, never when it is older or equal:
// the user may have updated it. A copy whose probe timed out is kept, and a
// copy is replaced for not running at most once per run. Elsewhere the bundled
// binary is used in place. found is false when nothing is bundled. When the
// copy fails, the in-bundle path is returned with the error.
func ResolveBundled(goos, exePath, supportDir string) (path string, found bool, err error) {
	return ResolveBundledWith(goos, exePath, supportDir, probeVersion)
}

// ResolveBundledWith is ResolveBundled with the version probe given.
func ResolveBundledWith(goos, exePath, supportDir string, version func(path string) (string, error)) (path string, found bool, err error) {
	if exePath == "" {
		return "", false, nil
	}
	bundled := filepath.Join(filepath.Dir(exePath), fssName(goos))
	if fi, statErr := os.Stat(bundled); statErr != nil || !fi.Mode().IsRegular() {
		return "", false, nil
	}
	if goos != "darwin" || supportDir == "" || !insideAppBundle(exePath) {
		return bundled, true, nil
	}
	dest := filepath.Join(supportDir, "FSS", "bin", fssName(goos))
	if fi, statErr := os.Stat(dest); statErr == nil && fi.Mode().IsRegular() {
		if shouldRefresh(bundled, dest, version) {
			if err := copyExecutable(bundled, dest); err != nil {
				return dest, true, fmt.Errorf("refreshing the copy of fss: %w", err)
			}
		}
		return dest, true, nil
	}
	if err := copyExecutable(bundled, dest); err != nil {
		return bundled, true, fmt.Errorf("copying bundled fss out of the app: %w", err)
	}
	return dest, true, nil
}

var (
	checkedPairs sync.Map
	replacedDest sync.Map
)

// fileKey identifies a file's content well enough to know it was looked at.
func fileKey(p string) string {
	fi, err := os.Stat(p)
	if err != nil {
		return p
	}
	return fmt.Sprintf("%s|%d|%d", p, fi.Size(), fi.ModTime().UnixNano())
}

// shouldRefresh is true when the copy cannot run (and the bundled fss can) or
// when both versions are plain releases and the bundled one is higher. A copy
// whose probe timed out may only be slow (a newer one being scanned), so it is
// kept, and a copy that cannot run is replaced once per run per path, so one
// that still fails is not copied again. Each pair of files is probed once per
// run, whatever the outcome, because the lookup runs before every call.
func shouldRefresh(bundled, dest string, version func(string) (string, error)) bool {
	key := fileKey(bundled) + "#" + fileKey(dest)
	if _, seen := checkedPairs.LoadOrStore(key, struct{}{}); seen {
		return false
	}
	bv, err := version(bundled)
	if err != nil {
		return false
	}
	dv, err := version(dest)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return false
		}
		_, again := replacedDest.LoadOrStore(dest, struct{}{})
		return !again
	}
	b, ok1 := parseSemver(bv)
	d, ok2 := parseSemver(dv)
	return ok1 && ok2 && b.greater(d)
}

// probeVersion runs `fss version --offline --format json`.
func probeVersion(path string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), handshakeTimeout)
	defer cancel()
	hs, err := fssrunner.New(path).Handshake(ctx)
	return hs.Version, err
}

func copyExecutable(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	out, err := os.CreateTemp(dir, ".fss-*.tmp")
	if err != nil {
		return err
	}
	tmp := out.Name()
	_, cerr := io.Copy(out, in)
	if cerr == nil {
		cerr = out.Chmod(0o755)
	}
	if clerr := out.Close(); cerr == nil {
		cerr = clerr
	}
	if cerr != nil {
		_ = os.Remove(tmp)
		return cerr
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}
