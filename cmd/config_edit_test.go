package cmd

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/adrg/xdg"

	"github.com/Anastylosis/FSS/internal/config"
)

// isolateConfig points XDG at fresh dirs for one test.
func isolateConfig(t *testing.T) (cfgPath string, dirs []string) {
	t.Helper()
	home, sys, data := t.TempDir(), t.TempDir(), t.TempDir()
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CONFIG_DIRS", sys)
	t.Setenv("XDG_DATA_HOME", data)
	xdg.Reload()
	return config.DefaultPath(), []string{home, sys, data}
}

func TestGoldenConfigInitSetGet(t *testing.T) {
	cfgPath, dirs := isolateConfig(t)
	run := func(name string, args ...string) string {
		t.Helper()
		out, err := runGolden(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		out = normalizeOut(out, dirs...)
		if name != "" {
			checkGolden(t, name, out)
		}
		return out
	}
	run("config_get_none.json.golden", "config", "get", "--format", "json")
	run("config_init_db.json.golden", "config", "init", "--db", "--format", "json")
	b, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(defaultConfig, "\ndb: \"\"\n", "\ndb: 'default'\n", 1)
	if !strings.HasPrefix(string(b), want) || !strings.HasSuffix(string(b), filepath.Join("fss", "export")+"'\n") {
		t.Fatalf("init --db changed more than the db line and out_dir:\n%s", b)
	}
	run("config_get.json.golden", "config", "get", "--format", "json")
	run("config_get.text.golden", "config", "get")
	run("config_set.json.golden", "config", "set", "delay", "750", "--format", "json")
	run("config_set.text.golden", "config", "set", "output", "json,csv")
	if got := run("", "config", "get", "delay"); got != "750\n" {
		t.Fatalf("get delay = %q", got)
	}
	run("config_set_unset.json.golden", "config", "set", "db", "--unset", "--format", "json")
}

func TestConfigSetThroughTheCommandKeepsEveryOtherByte(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	orig := "\xef\xbb\xbf# mine\r\nzzz_unknown: keep me\r\ndelay: 500 # pace\r\nstash:\r\n  url: \"http://x\"\r\noutput: json"
	if err := os.WriteFile(cfgPath, []byte(orig), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := runGolden(t, "config", "set", "delay", "900"); err != nil {
		t.Fatal(err)
	}
	if _, err := runGolden(t, "config", "set", "db", `C:\Users\it's\fss.db`); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cfgPath)
	want := "\xef\xbb\xbf# mine\r\nzzz_unknown: keep me\r\ndelay: 900 # pace\r\nstash:\r\n  url: \"http://x\"\r\noutput: json\r\ndb: 'C:\\Users\\it''s\\fss.db'\r\n"
	if string(b) != want {
		t.Fatalf("got  %q\nwant %q", b, want)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(cfgPath); fi.Mode().Perm() != 0o640 {
			t.Errorf("mode changed to %o", fi.Mode().Perm())
		}
	}
	c, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if v, set := c.DBSetting(); !set || v != `C:\Users\it's\fss.db` {
		t.Errorf("db read back as %q", v)
	}
}

func TestConfigSetRefusalsLeaveTheFileAlone(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if _, err := runGolden(t, "config", "set", "db", "default"); err == nil {
		t.Fatal("set without a config file must fail")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("set created a config file")
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, body string }{
		{"duplicate", "db: a\ndb: b\n"},
		{"anchor", "db: &x a\n"},
		{"unreadable yaml", "db: [\n"},
		{"invalid elsewhere", "delay: -4\ndb: a\n"},
	} {
		if err := os.WriteFile(cfgPath, []byte(tc.body), 0o600); err != nil {
			t.Fatal(err)
		}
		out, err := runGolden(t, "config", "set", "db", "x", "--format", "json")
		if err == nil || !strings.Contains(out, `"ok":false`) {
			t.Errorf("%s: not refused: %s", tc.name, out)
		}
		if b, _ := os.ReadFile(cfgPath); string(b) != tc.body {
			t.Errorf("%s: file changed to %q", tc.name, b)
		}
	}
}

func TestConfigSetFollowsASymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	cfgPath, _ := isolateConfig(t)
	target := filepath.Join(t.TempDir(), "dotfiles-config.yaml")
	if err := os.WriteFile(target, []byte("delay: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, cfgPath); err != nil {
		t.Fatal(err)
	}
	if _, err := runGolden(t, "config", "set", "delay", "2"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Lstat(cfgPath); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced")
	}
	if b, _ := os.ReadFile(target); string(b) != "delay: 2\n" {
		t.Fatalf("target = %q", b)
	}
}

func TestConfigWritesRefusedInAReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("directory permissions do not bind here")
	}
	cfgPath, _ := isolateConfig(t)
	dir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("delay: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	if _, err := runGolden(t, "config", "set", "delay", "2"); err == nil {
		t.Fatal("a write into a read-only directory must fail")
	}
	if b, _ := os.ReadFile(cfgPath); string(b) != "delay: 1\n" {
		t.Fatalf("file changed: %q", b)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Fatalf("left files behind: %v", entries)
	}

	_ = os.Chmod(dir, 0o700)
	_ = os.Remove(cfgPath)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	if _, err := runGolden(t, "config", "init", "--db"); err == nil {
		t.Fatal("init into a read-only directory must fail")
	}
	if _, err := os.Stat(cfgPath); !os.IsNotExist(err) {
		t.Fatal("init left a file")
	}
}

// The GUI reads this text to count and report an import, so it is pinned.
func TestGoldenImportText(t *testing.T) {
	_, dirs := isolateConfig(t)
	src := t.TempDir()
	files := map[string]string{
		"a.json":                      `{"schemaVersion":1,"studioUrl":"https://a.example/x","scrapedAt":"2026-01-01T00:00:00Z","sceneCount":2,"scenes":[{"id":"1","siteId":"s","studioUrl":"https://a.example/x","title":"t1","url":"https://a.example/1","scrapedAt":"2026-01-01T00:00:00Z"},{"id":"2","siteId":"s","studioUrl":"https://a.example/x","title":"t2","url":"https://a.example/2","scrapedAt":"2026-01-01T00:00:00Z"}]}`,
		"b.json":                      `{"schemaVersion":1,"studioUrl":"https://b.example/","scrapedAt":"2026-01-01T00:00:00Z","sceneCount":1,"scenes":[{"id":"9","siteId":"s","studioUrl":"https://b.example/","title":"t9","url":"https://b.example/9","scrapedAt":"2026-01-01T00:00:00Z"}]}`,
		"fss-stashbox-changelog.json": `[]`,
	}
	for i, name := range []string{"a.json", "b.json", "fss-stashbox-changelog.json"} {
		p := filepath.Join(src, name)
		if err := os.WriteFile(p, []byte(files[name]), 0o600); err != nil {
			t.Fatal(err)
		}
		ts := time.Date(2026, 1, 1, 0, i, 0, 0, time.UTC)
		if err := os.Chtimes(p, ts, ts); err != nil {
			t.Fatal(err)
		}
	}
	db := filepath.Join(t.TempDir(), "lib.db")
	for _, tc := range []struct{ name, flag string }{{"import_dry_run.text.golden", "--dry-run"}, {"import.text.golden", ""}} {
		args := []string{"import", "--db=" + db, src}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		out, err := runGolden(t, args...)
		if err != nil {
			t.Fatalf("a non-studio file in a folder is skipped, not a failure: %v", err)
		}
		checkGolden(t, tc.name, normalizeOut(out, append([]string{filepath.Dir(db), src}, dirs...)...))
	}
}

// A double-quoted Windows path is valid fss config (sanitizeWindowsPaths), so
// the presence scan must read it the same way the loader does.
func TestConfigGetAndSetWithAWindowsPath(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("out_dir: \"D:\\data\\fss\"\ndelay: 500\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runGolden(t, "config", "get", "--format", "json")
	if err != nil || !strings.Contains(out, `"delay":{"set":true,"value":500}`) || !strings.Contains(out, `"out_dir":{"set":true,"value":"D:/data/fss"}`) {
		t.Fatalf("get: %v\n%s", err, out)
	}
	out, err = runGolden(t, "config", "set", "delay", "750", "--format", "json")
	if err != nil || !strings.Contains(out, `"value":750,"previous":500`) {
		t.Fatalf("set: %v\n%s", err, out)
	}
}

func TestConfigInitDBOutDir(t *testing.T) {
	_, dirs := isolateConfig(t)
	want := filepath.Join(dirs[2], "fss", "export")
	if got, err := runGolden(t, "config", "init", "--db"); err != nil || !strings.Contains(got, "Studio files go to "+want+"\n") {
		t.Fatalf("text = %q, %v", got, err)
	}
	if got, _ := runGolden(t, "config", "get", "out_dir"); strings.TrimSpace(got) != want {
		t.Fatalf("out_dir = %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Dir(want)); err == nil {
		t.Fatal("config init created the data directory")
	}
}

func TestConfigInitWithoutDBLeavesOutDirDefault(t *testing.T) {
	isolateConfig(t)
	if _, err := runGolden(t, "config", "init"); err != nil {
		t.Fatal(err)
	}
	if got, _ := runGolden(t, "config", "get", "out_dir"); strings.TrimSpace(got) != "." {
		t.Fatalf("out_dir = %q", got)
	}
}

func TestWithOutDirSetKeepsExistingValue(t *testing.T) {
	abs := filepath.Join(t.TempDir(), "new")
	for _, body := range []string{"out_dir: .\n", "out_dir: \".\"\n", "out_dir: /mine\n"} {
		got, err := withOutDirSet(body, abs)
		if err != nil || got != body {
			t.Errorf("%q became %q, %v", body, got, err)
		}
	}
	got, err := withOutDirSet("delay: 5\n", abs)
	if err != nil || got != "delay: 5\nout_dir: '"+abs+"'\n" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestConfigSetOutDir(t *testing.T) {
	cfgPath, _ := isolateConfig(t)
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("out_dir: .\ndelay: 5\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"export", ".", ""} {
		out, err := runGolden(t, "config", "set", "out_dir", v, "--format", "json")
		if err == nil || !strings.Contains(out, `"code":"invalid_args"`) || !strings.Contains(out, `"reason":"invalid_value"`) {
			t.Errorf("%q not refused as invalid_args: %s", v, out)
		}
	}
	if out, err := runGolden(t, "config", "set", "out_dir", "--unset", "--format", "json"); err == nil || !strings.Contains(out, `"ok":false`) {
		t.Errorf("--unset not refused: %s", out)
	}
	if b, _ := os.ReadFile(cfgPath); string(b) != "out_dir: .\ndelay: 5\n" {
		t.Fatalf("refusals changed the file: %q", b)
	}
	dir := t.TempDir()
	if _, err := runGolden(t, "config", "set", "out_dir", dir); err != nil {
		t.Fatal(err)
	}
	c, err := config.LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if c.OutDir != dir {
		t.Errorf("out_dir read back as %q, want %q", c.OutDir, dir)
	}
	if got, _ := runGolden(t, "config", "get", "out_dir"); got != dir+"\n" {
		t.Errorf("config get out_dir = %q", got)
	}
}
