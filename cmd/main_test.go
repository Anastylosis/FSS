package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/adrg/xdg"
)

// TestMain points every XDG directory at a scratch dir. Tests that drive
// rootCmd load config the way a real run does, and with the operator's own
// config that meant writing into their real database.
func TestMain(m *testing.M) {
	// Re-exec hook for tests that need a real fss process (stdin, exit code);
	// the parent points XDG at its own temp dir.
	if os.Getenv("FSS_TEST_RUN_FSS") == "1" {
		Execute()
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "fss-cmd-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// The *_DIRS pair must be set, not unset: unset, they fall back to system
	// folders, which on Windows include the user's own Roaming profile.
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME", "XDG_CACHE_HOME", "XDG_CONFIG_DIRS", "XDG_DATA_DIRS"} {
		_ = os.Setenv(k, filepath.Join(dir, k))
	}
	_ = os.Unsetenv("FSS_LANG")
	xdg.Reload()
	for _, d := range append([]string{xdg.ConfigHome, xdg.DataHome}, xdg.ConfigDirs...) {
		if !strings.HasPrefix(d, dir) {
			fmt.Fprintf(os.Stderr, "test config folder %s is outside the scratch dir %s\n", d, dir)
			os.Exit(1)
		}
	}
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}
