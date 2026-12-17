package all

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/adrg/xdg"

	"github.com/Anastylosis/FSS/internal/config"
)

// TestMain keeps the registry tests off the developer's real config: scrapers
// such as stashbox read it through config.Load on first use.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "fss-all-test-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// The *_DIRS variable must be set, not unset: unset, it falls back to
	// system folders.
	for _, k := range []string{"XDG_CONFIG_HOME", "XDG_CONFIG_DIRS", "XDG_DATA_HOME"} {
		_ = os.Setenv(k, filepath.Join(dir, k))
	}
	xdg.Reload()
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

func TestConfigIsIsolated(t *testing.T) {
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Stashbox) != 0 {
		t.Errorf("config.Load saw %d stashbox entries from outside the test sandbox", len(cfg.Stashbox))
	}
}
