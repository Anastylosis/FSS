package bridge

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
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
// it copies that fss once to <supportDir>/FSS/bin and returns the copy, so
// self-update never rewrites the signed bundle; an existing copy is never
// overwritten because the user may have updated it. Elsewhere the bundled
// binary is used in place. found is false when nothing is bundled. When the
// copy fails, the in-bundle path is returned with the error.
func ResolveBundled(goos, exePath, supportDir string) (path string, found bool, err error) {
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
		return dest, true, nil
	}
	if err := copyExecutable(bundled, dest); err != nil {
		return bundled, true, fmt.Errorf("copying bundled fss out of the app: %w", err)
	}
	return dest, true, nil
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
