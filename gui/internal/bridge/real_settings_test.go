package bridge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// TestRealConfigInit drives the settings-file methods against a real fss with
// every config and data directory pointed at a temp dir, and no network.
func TestRealConfigInit(t *testing.T) {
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
	bin := filepath.Join(t.TempDir(), "fss")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	build := exec.Command(goBin, "build", "-o", bin, ".")
	build.Dir = root
	build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOFLAGS=")
	if msg, err := build.CombinedOutput(); err != nil {
		t.Skipf("cannot build fss: %v\n%s", err, msg)
	}

	tmp := t.TempDir()
	var env []string
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_DIRS"} {
		d := filepath.Join(tmp, strings.ToLower(k))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		env = append(env, k+"="+d)
	}
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	for _, e := range env {
		k, v, _ := strings.Cut(e, "=")
		t.Setenv(k, v)
	}

	svc := New(Config{
		SettingsPath: filepath.Join(tmp, "gui-settings.json"),
		Locate:       func(string) (string, string, error) { return bin, SourceSetting, nil },
		Logf:         func(string, ...any) {},
	})
	ctx := context.Background()

	before, err := svc.LibrarySettings(ctx)
	if err != nil || before.Exists || before.Path == "" || before.Delay.State != CfgAbsent {
		t.Fatalf("before: %+v, %v", before, err)
	}
	if !strings.HasPrefix(before.Path, tmp) {
		t.Fatalf("config path escapes the temp dir: %s", before.Path)
	}

	created, err := svc.CreateConfigFile(ctx)
	if err != nil || created.Path != before.Path {
		t.Fatalf("create: %+v, %v", created, err)
	}
	after, err := svc.LibrarySettings(ctx)
	if err != nil || !after.Exists || after.Unreadable {
		t.Fatalf("after: %+v, %v", after, err)
	}
	t.Logf("generated file read as: %+v", after)
	if after.Delay != (IntSetting{CfgSet, 500}) || after.Database.State != DBOff || after.OutDir.Value != "." ||
		after.Output.State != CfgSet || len(after.Output.Values) != 1 || after.Output.Values[0] != "json" {
		t.Fatalf("unexpected values: %+v", after)
	}

	edited := []byte("# mine\ndelay: 900\n")
	if err := os.WriteFile(after.Path, edited, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateConfigFile(ctx); MapError(err) == nil {
		t.Fatal("create over an existing file must be refused")
	}
	// fss itself refuses too, and leaves the file alone.
	cmd := exec.Command(bin, "config", "init")
	if err := cmd.Run(); err == nil {
		t.Fatal("fss config init overwrote an existing file")
	}
	if b, _ := os.ReadFile(after.Path); string(b) != string(edited) {
		t.Fatalf("file changed: %q", b)
	}
}
