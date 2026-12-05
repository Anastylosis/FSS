package cmd

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

// newMCPDBFixture serves a database holding the fixture's scenes (plus two
// priced creator stores) while out_dir is an empty directory, so any scene a
// tool returns can only have come from the database.
func newMCPDBFixture(t *testing.T, sceneDB string) (*mcpFixture, string) {
	t.Helper()
	base := newMCPFixture(t)
	sq, err := store.NewSQLite(base.db)
	if err != nil {
		t.Fatal(err)
	}
	for url, sc := range map[string]models.Scene{storeA: priced(storeA, "Alpha Scene", 30), storeB: priced(storeB, "Alpha Scene", 10)} {
		if err := sq.Save(store.KeyFor(url), []models.Scene{sc}); err != nil {
			t.Fatal(err)
		}
		if err := sq.UpsertStudio(store.KeyFor(url), models.Studio{URL: url, SiteID: "t", AddedAt: time.Now().UTC()}); err != nil {
			t.Fatal(err)
		}
	}
	_ = sq.Close()

	empty := t.TempDir()
	c := &config.Config{OutDir: empty, CreatorsDir: base.cfg.CreatorsDir}
	if sceneDB == "default" {
		sceneDB = base.db
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServerDB(c, sceneDB).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return &mcpFixture{cfg: c, dir: empty, db: base.db, session: cs}, base.db
}

func TestMCPDBFlagServesScenesFromDatabase(t *testing.T) {
	f, db := newMCPDBFixture(t, "default")
	var sc scenesResult
	f.callOK(t, "find_scenes", map[string]any{"from_studio": []string{mcpStore}}, &sc)
	if sc.Source.Kind != "db" || sc.Source.Path != db || sc.Total != 2 {
		t.Errorf("scenes = %+v, want 2 scenes from the database %s", sc, db)
	}
}

func TestMCPConfiguredDBAloneStaysJSON(t *testing.T) {
	f := newMCPFixture(t)
	f.cfg.DB = &f.db
	var sc scenesResult
	f.callOK(t, "find_scenes", nil, &sc)
	if sc.Source.Kind != "json" || sc.Source.Path != f.dir {
		t.Errorf("source = %+v, want JSON in %s although db: is configured", sc.Source, f.dir)
	}
}

func TestMCPDBFlagMissingFileFailsAtStartup(t *testing.T) {
	root := t.TempDir()
	missing := filepath.Join(root, "sub", "none.db")
	before := snapshotTree(t, root)

	for _, args := range [][]string{{"--db=" + missing}, {"--db"}} {
		c := &cobra.Command{Use: "mcp"}
		addMCPFlags(c)
		if err := c.ParseFlags(args); err != nil {
			t.Fatal(err)
		}
		conf := &config.Config{}
		if args[0] == "--db" {
			conf.DB = &missing
		}
		path, err := mcpSceneDB(c, conf)
		if err == nil || path != "" {
			t.Errorf("%v: got path %q, err %v; want a startup error", args, path, err)
		}
	}
	if after := snapshotTree(t, root); !slices.Equal(before, after) {
		t.Errorf("filesystem changed: %v -> %v", before, after)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("database was created: %v", err)
	}
}

func TestMCPSceneDBResolution(t *testing.T) {
	db := filepath.Join(t.TempDir(), "x.db")
	if err := os.WriteFile(db, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		args []string
		conf *config.Config
		want string
	}{
		{"absent keeps JSON even with db configured", nil, &config.Config{DB: &db}, ""},
		{"bare flag is the configured db", []string{"--db"}, &config.Config{DB: &db}, db},
		{"value is that file", []string{"--db=" + db}, &config.Config{}, db},
		{"empty value opts out", []string{"--db="}, &config.Config{DB: &db}, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &cobra.Command{Use: "mcp"}
			addMCPFlags(c)
			if err := c.ParseFlags(tc.args); err != nil {
				t.Fatal(err)
			}
			got, err := mcpSceneDB(c, tc.conf)
			if err != nil || got != tc.want {
				t.Errorf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestMCPDBFlagCompareAndStashPreview(t *testing.T) {
	f, _ := newMCPDBFixture(t, "default")

	var cmp compareResultJSON
	f.callOK(t, "compare_creator", map[string]any{"from_creator": []string{"Someone"}}, &cmp)
	if len(cmp.Creators) != 1 || cmp.Creators[0].Name != "Someone" {
		t.Errorf("compare = %+v", cmp)
	}

	srv := stashJSONServer(t, `[{"id":"7","title":"","files":[{"path":"/v/Alpha Scene.mp4","basename":"Alpha Scene.mp4"}]}]`)
	f.cfg.Stash = config.StashConfig{URL: srv.URL, Tag: "fss-imported"}
	var res importResultJSON
	f.callOK(t, "stash_import_preview", map[string]any{"from_studio": []string{mcpStore}}, &res)
	if res.Stats.Total != 1 || len(res.Scenes) != 1 || res.Scenes[0].Status != "wouldUpdate" {
		t.Errorf("preview = %+v", res)
	}
}

func TestMCPRelativeOutDirReportsAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	writeScenesFile(t, dir, "a.json", mcpStore, mcpScenes(mcpStore))
	t.Chdir(dir)
	c := &config.Config{OutDir: "."}
	cs := connectMCP(t, c)
	var sc scenesResult
	f := &mcpFixture{session: cs}
	f.callOK(t, "find_scenes", nil, &sc)
	want, _ := filepath.EvalSymlinks(dir)
	got, _ := filepath.EvalSymlinks(sc.Source.Path)
	if sc.Total != 2 || got != want {
		t.Errorf("source.path = %q, want %q (total %d)", sc.Source.Path, want, sc.Total)
	}
}
