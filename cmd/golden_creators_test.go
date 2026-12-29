package cmd

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/adrg/xdg"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

func TestGoldenCreators(t *testing.T) {
	cdir := t.TempDir()
	yaml := "name: Jane Eyre\naliases: [Jane E]\nstores:\n  - url: https://a.example.com/jane\n    delay: 1500\n    language: de\n    note: main shop\n  - url: https://b.example.com/jane\n    enabled: false\n"
	if err := os.WriteFile(filepath.Join(cdir, "jane.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runGolden(t, "creators", "--creators-dir", cdir)
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "creators.text.golden", normalizeOut(out, cdir))
	out, err = runGolden(t, "creators", "--creators-dir", cdir, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "creators.json.golden", normalizeOut(out, cdir))

	for i, name := range []string{"Ishmael", "Hester Prynne"} {
		body := "name: " + name + "\nstores:\n  - url: https://c.example.com/" + strconv.Itoa(i) + "\n"
		if err := os.WriteFile(filepath.Join(cdir, strconv.Itoa(i)+".yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, args := range map[string][]string{
		"creators_paged.text.golden":    {"--limit", "1", "--offset", "1"},
		"creators_paged.json.golden":    {"--limit", "1", "--offset", "1", "--format", "json"},
		"creators_name.json.golden":     {"--name", "jane e", "--format", "json"},
		"creators_no_match.text.golden": {"--name", "nobody"},
	} {
		out, err := runGolden(t, append([]string{"creators", "--creators-dir", cdir}, args...)...)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, name, normalizeOut(out, cdir))
	}

	empty := t.TempDir()
	out, err = runGolden(t, "creators", "--creators-dir", empty, "--format", "json")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "creators_empty.json.golden", normalizeOut(out, empty))
}

func TestCreatorsCoreLastScraped(t *testing.T) {
	cdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cdir, "j.yaml"), []byte("name: J\nstores:\n  - url: https://a.example.com/j\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(t.TempDir(), "c.db")
	st, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	ts := time.Date(2025, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := st.UpsertStudio(store.KeyFor("https://a.example.com/j"), models.Studio{URL: "https://a.example.com/j", SiteID: "a", AddedAt: ts, LastScrapedAt: &ts}); err != nil {
		t.Fatal(err)
	}
	_ = st.Close()
	res, err := creatorsCore(t.Context(), &config.Config{DB: &db}, creatorsListOpts{dir: cdir})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Creators[0].Stores[0].LastScrapedAt; got == nil || !got.Equal(ts) {
		t.Fatalf("lastScraped = %v, want %v", got, ts)
	}
}

func TestCreatorsJSONBadDirIsEnvelope(t *testing.T) {
	d := t.TempDir()
	if err := os.WriteFile(filepath.Join(d, "bad.yaml"), []byte("name: [unclosed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := runGolden(t, "creators", "--creators-dir", d, "--format", "json")
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.HasPrefix(out, `{"formatVersion":1,"command":"creators","ok":false,"result":null,"error":{"code":"config"`) {
		t.Errorf("unexpected envelope: %s", out)
	}
}

func TestGoldenConfigPath(t *testing.T) {
	home, dirs := t.TempDir(), t.TempDir()
	t.Cleanup(xdg.Reload)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CONFIG_DIRS", dirs)
	xdg.Reload()
	cfgDir := filepath.Dir(filepath.Dir(config.DefaultPath()))
	run := func(name string, args ...string) {
		t.Helper()
		out, err := runGolden(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		checkGolden(t, name, normalizeOut(out, append([]string{cfgDir}, xdg.ConfigDirs...)...))
	}
	run("config_path.text.golden", "config", "path")
	run("config_path.json.golden", "config", "path", "--format", "json")

	p := filepath.Join(cfgDir, "fss", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("delay: 500\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(p) })
	run("config_path_inuse.text.golden", "config", "path")
	run("config_path_inuse.json.golden", "config", "path", "--format", "json")
}
