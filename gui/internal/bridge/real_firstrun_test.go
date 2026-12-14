package bridge

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

var (
	realFssOnce sync.Once
	realFssBin  string
	realFssErr  string
)

// realFss builds the fss in this tree once per test binary.
func realFss(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("-short")
	}
	realFssOnce.Do(func() {
		root, err := filepath.Abs(filepath.Join("..", "..", ".."))
		if err != nil {
			realFssErr = err.Error()
			return
		}
		if mod, err := os.ReadFile(filepath.Join(root, "go.mod")); err != nil || !strings.HasPrefix(string(mod), "module github.com/Anastylosis/FSS\n") {
			realFssErr = "fss tree not present"
			return
		}
		dir, err := os.MkdirTemp("", "fss-gui-realfss-")
		if err != nil {
			realFssErr = err.Error()
			return
		}
		bin := filepath.Join(dir, "fss")
		if runtime.GOOS == "windows" {
			bin += ".exe"
		}
		build := exec.Command("go", "build", "-o", bin, ".")
		build.Dir = root
		build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOFLAGS=")
		if msg, err := build.CombinedOutput(); err != nil {
			realFssErr = "cannot build fss: " + err.Error() + "\n" + string(msg)
			return
		}
		realFssBin = bin
	})
	if realFssBin == "" {
		t.Skip(realFssErr)
	}
	return realFssBin
}

type realEnv struct {
	svc               *Service
	tmp, cfgDir, data string
	cfgFile, outDir   string
}

// newRealEnv points every config and data directory at a temp tree, with no
// network, and works in a folder of its own.
func newRealEnv(t *testing.T) *realEnv {
	t.Helper()
	bin := realFss(t)
	tmp := t.TempDir()
	dirs := map[string]string{}
	for _, k := range []string{"HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME", "APPDATA", "LOCALAPPDATA", "XDG_CONFIG_DIRS"} {
		d := filepath.Join(tmp, strings.ToLower(k))
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv(k, d)
		dirs[k] = d
	}
	work := filepath.Join(tmp, "work")
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(work)
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	e := &realEnv{tmp: tmp, data: dirs["XDG_DATA_HOME"], outDir: work}
	e.cfgDir = filepath.Join(dirs["XDG_CONFIG_HOME"], "fss")
	e.cfgFile = filepath.Join(e.cfgDir, "config.yaml")
	e.svc = New(Config{
		SettingsPath: filepath.Join(tmp, "gui", "settings.json"),
		Locate:       func(string) (string, string, error) { return bin, SourceSetting, nil },
		Logf:         t.Logf,
	})
	return e
}

func (e *realEnv) writeConfig(t *testing.T, body string) {
	t.Helper()
	if err := os.MkdirAll(e.cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.cfgFile, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (e *realEnv) config(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(e.cfgFile)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(b)
}

func readOnly(t *testing.T, dir string) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not bind here")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
}

const cliConfig = "# my settings\r\ndelay: 900   # slow site\r\noutput: json\r\nstash:\r\n  url: \"http://stash.local:9999\"\r\n"

func TestRealFirstRunNewUser(t *testing.T) {
	e := newRealEnv(t)
	ctx := context.Background()
	before := treeOf(t, e.tmp)
	l, err := e.svc.LibrarySettings(ctx)
	if err != nil || l.Step != StepNew || l.Exists {
		t.Fatalf("%+v %v", l, err)
	}
	sameTree(t, before, treeOf(t, e.tmp))

	l, err = e.svc.SetUpLibrary(ctx)
	if err != nil || l.Step != StepReady || l.Database.State != DBDefault || l.DatabaseExists {
		t.Fatalf("set up: %+v %v", l, err)
	}
	cfg := e.config(t)
	if !strings.Contains(cfg, "\ndb: 'default'\n") || !strings.Contains(cfg, "\noutput: json\n") {
		t.Fatalf("config:\n%s", cfg)
	}
	if _, err := os.Stat(filepath.Join(e.data, "fss", "fss.db")); !os.IsNotExist(err) {
		t.Fatal("setting up created the database before anything was added")
	}
	// Repeating is safe: the existing file is left alone.
	if _, err := e.svc.SetUpLibrary(ctx); MapError(err).Code != "config_exists" || e.config(t) != cfg {
		t.Fatalf("second set up: %v", err)
	}
	res, err := e.svc.ListStudios(ctx, fssrunner.StudiosQuery{Limit: 50})
	if err != nil || res.Total == nil || *res.Total != 0 {
		t.Fatalf("empty library: %+v %v", res, err)
	}
}

func TestRealFirstRunReadOnlyConfigDir(t *testing.T) {
	e := newRealEnv(t)
	readOnly(t, filepath.Dir(e.cfgDir))
	before := treeOf(t, e.tmp)
	_, err := e.svc.SetUpLibrary(context.Background())
	if be := MapError(err); be == nil || be.Detail == "" {
		t.Fatalf("err %v", err)
	}
	sameTree(t, before, treeOf(t, e.tmp))
}

func TestRealFirstRunExistingConfig(t *testing.T) {
	ctx := context.Background()
	t.Run("without db", func(t *testing.T) {
		e := newRealEnv(t)
		e.writeConfig(t, cliConfig)
		l, err := e.svc.LibrarySettings(ctx)
		if err != nil || l.Step != StepChoose || l.Database.State != CfgAbsent || l.Delay.Value != 900 {
			t.Fatalf("%+v %v", l, err)
		}
		if _, err := e.svc.SetUpLibrary(ctx); MapError(err).Code != "config_exists" || e.config(t) != cliConfig {
			t.Fatalf("set up over an existing config: %v", err)
		}
		if _, err := e.svc.SetDatabaseNotNow(true); err != nil || e.config(t) != cliConfig {
			t.Fatal("Not now must not touch fss's config")
		}
		l, err = e.svc.UseDatabase(ctx)
		if err != nil || l.Step != StepReady {
			t.Fatalf("%+v %v", l, err)
		}
		if got := e.config(t); got != cliConfig+"db: 'default'\r\n" {
			t.Fatalf("config changed beyond the db line:\n%q", got)
		}
		if again, _ := e.svc.LibrarySettings(ctx); again.NotNow {
			t.Fatal("Not now outlived the yes")
		}
	})
	t.Run("db empty on purpose", func(t *testing.T) {
		e := newRealEnv(t)
		e.writeConfig(t, "db: \"\"  # flat\nout_dir: .\n")
		l, err := e.svc.LibrarySettings(ctx)
		if err != nil || l.Step != StepChoose || l.Database.State != DBOff {
			t.Fatalf("%+v %v", l, err)
		}
		if _, err := e.svc.UseDatabase(ctx); err != nil || e.config(t) != "db: 'default'  # flat\nout_dir: .\n" {
			t.Fatalf("%v %q", err, e.config(t))
		}
	})
	t.Run("with db", func(t *testing.T) {
		e := newRealEnv(t)
		e.writeConfig(t, "db: /somewhere/else.db\n")
		l, err := e.svc.LibrarySettings(ctx)
		if err != nil || l.Step != StepReady || l.Database.State != DBCustom {
			t.Fatalf("%+v %v", l, err)
		}
		if _, err := e.svc.UseDatabase(ctx); err != nil || e.config(t) != "db: /somewhere/else.db\n" {
			t.Fatalf("%v %q", err, e.config(t))
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		e := newRealEnv(t)
		e.writeConfig(t, "db: [\n")
		l, err := e.svc.LibrarySettings(ctx)
		if err != nil || l.Step != StepUnreadable || l.Error == nil {
			t.Fatalf("%+v %v", l, err)
		}
		if _, err := e.svc.UseDatabase(ctx); err == nil || e.config(t) != "db: [\n" {
			t.Fatalf("%v %q", err, e.config(t))
		}
		if _, err := e.svc.SetDelay(ctx, 10); err == nil || e.config(t) != "db: [\n" {
			t.Fatalf("%v %q", err, e.config(t))
		}
		if _, err := e.svc.ListStudios(ctx, fssrunner.StudiosQuery{}); MapError(err).Code != fssrunner.CodeConfig {
			t.Fatalf("list on an unreadable config: %v", err)
		}
	})
	t.Run("read-only config dir", func(t *testing.T) {
		e := newRealEnv(t)
		e.writeConfig(t, cliConfig)
		readOnly(t, e.cfgDir)
		before := treeOf(t, e.tmp)
		if _, err := e.svc.UseDatabase(ctx); MapError(err) == nil {
			t.Fatal("a write into a read-only folder must fail")
		}
		if e.config(t) != cliConfig {
			t.Fatal("config changed")
		}
		sameTree(t, before, treeOf(t, e.tmp))
	})
}

func TestRealImportOffer(t *testing.T) {
	ctx := context.Background()
	e := newRealEnv(t)
	e.writeConfig(t, "out_dir: "+filepath.ToSlash(e.outDir)+"\n")
	for name, body := range map[string]string{"a.json": studioA, "b.json": studioB, "fss-stashbox-changelog.json": "[]", "broken.json": "{"} {
		if err := os.WriteFile(filepath.Join(e.outDir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.svc.ImportPreview(ctx); MapError(err).Code != CodeNotSetUp {
		t.Fatalf("preview before the database is on: %v", err)
	}
	if _, err := e.svc.UseDatabase(ctx); err != nil {
		t.Fatal(err)
	}
	before := treeOf(t, e.tmp)
	pre, err := e.svc.ImportPreview(ctx)
	if err != nil || !pre.DryRun || pre.Studios != 2 || pre.Scenes != 4 || len(pre.Skipped) != 1 {
		t.Fatalf("preview: %+v %v", pre, err)
	}
	sameTree(t, before, treeOf(t, e.tmp))

	got, err := e.svc.ImportLibrary(ctx)
	if err != nil || got.DryRun || got.Studios != 2 || len(got.Skipped) != 1 || !strings.Contains(got.Skipped[0].File, "broken") {
		t.Fatalf("import: %+v %v", got, err)
	}
	res, err := e.svc.ListStudios(ctx, fssrunner.StudiosQuery{Limit: 50})
	if err != nil || res.Total == nil || *res.Total != 2 {
		t.Fatalf("after import: %+v %v", res, err)
	}
	// Merging makes a second import harmless.
	if again, err := e.svc.ImportLibrary(ctx); err != nil || again.Studios != 2 {
		t.Fatalf("again: %+v %v", again, err)
	}

	empty := newRealEnv(t)
	empty.writeConfig(t, "db: default\nout_dir: "+filepath.ToSlash(filepath.Join(empty.tmp, "nothing-here"))+"\n")
	if err := os.Mkdir(filepath.Join(empty.tmp, "nothing-here"), 0o755); err != nil {
		t.Fatal(err)
	}
	if pre, err := empty.svc.ImportPreview(ctx); err != nil || !pre.NoFiles || pre.Studios != 0 {
		t.Fatalf("a folder with no studio files: %+v %v", pre, err)
	}
}

func TestMain(m *testing.M) {
	code := m.Run()
	if realFssBin != "" {
		_ = os.RemoveAll(filepath.Dir(realFssBin))
	}
	os.Exit(code)
}

func TestRealSetExportFolder(t *testing.T) {
	e := newRealEnv(t)
	ctx := context.Background()
	e.writeConfig(t, "db: default\nout_dir: .\n")
	l, err := e.svc.LibrarySettings(ctx)
	if err != nil || l.ExportFolder.Ready || !l.ExportFolder.UpdatesHeld || !filepath.IsAbs(l.ExportFolder.Suggested) {
		t.Fatalf("%+v %v", l.ExportFolder, err)
	}
	if _, err := e.svc.StartScrape(ScrapeOptions{Targets: []string{"https://example.invalid/x"}}); MapError(err).Code != CodeExportFolderNeeded {
		t.Fatalf("update not held: %v", err)
	}
	l, err = e.svc.SetExportFolder(ctx, l.ExportFolder.Suggested)
	if err != nil || !l.ExportFolder.Ready || l.ExportFolder.UpdatesHeld {
		t.Fatalf("%+v %v", l.ExportFolder, err)
	}
	if got := e.config(t); !strings.Contains(got, "out_dir: '") || strings.Contains(got, "out_dir: .") {
		t.Fatalf("config = %q", got)
	}
}
