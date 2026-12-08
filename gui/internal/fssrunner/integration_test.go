package fssrunner

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// buildRealFSS builds fss from the parent tree, or skips.
func buildRealFSS(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("-short")
	}
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil || !strings.HasPrefix(string(mod), "module github.com/Anastylosis/FSS\n") {
		t.Skip("fss tree not present")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not on PATH")
	}
	out := filepath.Join(t.TempDir(), "fss")
	if runtime.GOOS == "windows" {
		out += ".exe"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, goBin, "build", "-o", out, ".")
	build.Dir = root
	build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOFLAGS=")
	if msg, err := build.CombinedOutput(); err != nil {
		t.Skipf("cannot build fss: %v\n%s", err, msg)
	}
	return out
}

func TestRealFSS(t *testing.T) {
	bin := buildRealFSS(t)
	tmp := t.TempDir()
	dirs := map[string]string{}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "XDG_CONFIG_DIRS", "APPDATA", "LOCALAPPDATA"} {
		d := filepath.Join(tmp, strings.ToLower(k))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		dirs[k] = d
	}
	r := New(bin)
	r.Dir = tmp
	for k, d := range dirs {
		r.Env = append(r.Env, k+"="+d)
	}
	// Any accidental request fails fast instead of reaching the network.
	r.Env = append(r.Env, "HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1", "NO_PROXY=")

	ctx := context.Background()
	h, err := r.Handshake(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !h.Supported(1, 1) || h.OS != runtime.GOOS || h.Arch != runtime.GOARCH || h.Version == "" {
		t.Fatalf("handshake = %+v", h)
	}

	cp, err := r.ConfigPath(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cp.Exists || len(cp.Searched) == 0 {
		t.Fatalf("config path = %+v", cp)
	}
	if runtime.GOOS != "windows" && !strings.HasPrefix(cp.Path, dirs["XDG_CONFIG_HOME"]) {
		t.Fatalf("config path %q is outside the temp XDG dir", cp.Path)
	}
}

func TestRealFSSCapabilities(t *testing.T) {
	r := New(buildRealFSS(t))
	caps, err := r.Capabilities(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !caps.Progress || !caps.StdinCancel || !caps.ConfigEdit || !caps.TargetsFrom || !caps.Forget {
		t.Fatalf("%+v", caps)
	}
}
