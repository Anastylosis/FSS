package cmd

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/models"
)

func dbFlagCmd(t *testing.T, args ...string) *cobra.Command {
	t.Helper()
	c := &cobra.Command{Use: "x"}
	c.Flags().String("db", "", "")
	c.Flags().Lookup("db").NoOptDefVal = "default"
	if err := c.ParseFlags(args); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestDBPathForMatchesResolveDBPath(t *testing.T) {
	configs := map[string]*config.Config{
		"nil cfg":      nil,
		"unset":        {},
		"empty":        {DB: config.DBRef("")},
		"literal":      {DB: config.DBRef("/from/config.db")},
		"default word": {DB: config.DBRef("default")},
	}
	flags := map[string][]string{
		"absent":    nil,
		"empty":     {"--db="},
		"bare":      {"--db"},
		"explicit":  {"--db=default"},
		"path":      {"--db=/from/flag.db"},
		"rel path":  {"--db=rel.db"},
		"bare+next": {"--db", "--other"},
	}
	for cn, conf := range configs {
		for fn, args := range flags {
			if fn == "bare+next" {
				continue
			}
			t.Run(cn+"/"+fn, func(t *testing.T) {
				withCfg(t, conf)
				c := dbFlagCmd(t, args...)
				var db *string
				if c.Flags().Changed("db") {
					v, _ := c.Flags().GetString("db")
					db = &v
				}
				if got, want := dbPathFor(conf, db), resolveDBPath(c); got != want {
					t.Errorf("dbPathFor = %q, resolveDBPath = %q", got, want)
				}
			})
		}
	}
}

func TestDBPathForTriState(t *testing.T) {
	str := func(s string) *string { return &s }
	conf := &config.Config{DB: config.DBRef("/cfg.db")}
	for _, tc := range []struct {
		name string
		db   *string
		want string
	}{
		{"nil uses config", nil, "/cfg.db"},
		{"empty opts out", str(""), ""},
		{"default uses config", str("default"), "/cfg.db"},
		{"path wins", str("/x.db"), "/x.db"},
	} {
		if got := dbPathFor(conf, tc.db); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := dbPathFor(nil, str("default")); got != config.DefaultDBPath() {
		t.Errorf("default with no config = %q", got)
	}
}

func TestSourceOptsFromDBOnlyWhenChanged(t *testing.T) {
	c := &cobra.Command{Use: "x"}
	addSceneSourceFlags(c)
	if o := sourceOptsFrom(c); o.db != nil {
		t.Errorf("absent flag gave db = %q", *o.db)
	}
	if err := c.ParseFlags([]string{"--db="}); err != nil {
		t.Fatal(err)
	}
	if o := sourceOptsFrom(c); o.db == nil || *o.db != "" {
		t.Errorf("--db= gave %v", o.db)
	}
	bare := &cobra.Command{Use: "y"}
	if o := sourceOptsFrom(bare); o.db != nil || o.creatorsDir != "" {
		t.Errorf("command without flags gave %+v", o)
	}
}

func TestLoadRawScenesKeepsDeletedAndAllowsEmpty(t *testing.T) {
	dir := t.TempDir()
	now := time.Now().UTC()
	writeScenesFile(t, dir, "s.json", "https://example.com", []models.Scene{
		{ID: "1", SiteID: "s", StudioURL: "https://example.com", Title: "Live"},
		{ID: "2", SiteID: "s", StudioURL: "https://example.com", Title: "Gone", DeletedAt: &now},
	})
	c := &config.Config{OutDir: dir}

	raw, src, names, err := loadRawScenes(c, sourceOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 2 || src.kind != "json" || src.desc != dir || names != nil {
		t.Errorf("raw = %d scenes, src = %+v, names = %v", len(raw), src, names)
	}
	kept, _, err := loadScenes(c, sourceOpts{})
	if err != nil || len(kept) != 1 || kept[0].ID != "1" {
		t.Errorf("loadScenes = %v, %v", ids(kept), err)
	}
	all, _, err := loadScenes(c, sourceOpts{includeDeleted: true})
	if err != nil || len(all) != 2 {
		t.Errorf("includeDeleted = %v, %v", ids(all), err)
	}

	// A filter matching nothing is an error for loadScenes, not for the raw loader.
	if _, _, err := loadScenes(c, sourceOpts{performers: []string{"Nobody"}}); err == nil {
		t.Error("loadScenes should reject a filter that matches nothing")
	}
	if _, _, _, err := loadRawScenes(c, sourceOpts{performers: []string{"Nobody"}}); err != nil {
		t.Errorf("loadRawScenes must ignore filters: %v", err)
	}

	empty := t.TempDir()
	if raw, _, _, err := loadRawScenes(&config.Config{OutDir: empty}, sourceOpts{}); err != nil || len(raw) != 0 {
		t.Errorf("empty dir: %d scenes, %v", len(raw), err)
	}
	if _, _, err := loadScenes(&config.Config{OutDir: empty}, sourceOpts{}); err == nil || !strings.Contains(err.Error(), "no FSS scenes found") {
		t.Errorf("loadScenes on empty dir: %v", err)
	}
}

func TestLoadRawScenesDBConflict(t *testing.T) {
	db := ""
	_, _, _, err := loadRawScenes(nil, sourceOpts{db: &db, dir: "x"})
	if err == nil || !strings.Contains(err.Error(), "cannot be combined") {
		t.Errorf("err = %v", err)
	}
	_, _, _, err = loadRawScenes(nil, sourceOpts{db: &db})
	if err == nil || !strings.Contains(err.Error(), "--db is required") {
		t.Errorf("explicit empty db: %v", err)
	}
}

func TestLoadRawScenesFromDBReturnsNames(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "fss.db")
	seedTestDB(t, dbPath, "https://example.com", "Alpha", "Beta")
	raw, src, names, err := loadRawScenes(&config.Config{}, sourceOpts{db: &dbPath})
	if err != nil {
		t.Fatal(err)
	}
	if src.kind != "db" || len(raw) != 2 || len(names) != 1 {
		t.Errorf("src = %+v, scenes = %d, names = %v", src, len(raw), names)
	}
}

func TestMatchScenesParityWithFilterScenes(t *testing.T) {
	names := map[string]string{"https://other.example.com": "Other Net"}
	cases := []struct{ studios, performers []string }{
		{nil, nil},
		{[]string{"SLR Originals"}, nil},
		{[]string{"https://network.example.com"}, nil},
		{[]string{"Other Net"}, nil},
		{nil, []string{"bob"}},
		{[]string{"perVRt"}, []string{"Bob"}},
	}
	for _, tc := range cases {
		want, err := filterScenes(filterFixture, tc.studios, tc.performers, names)
		if err != nil {
			t.Fatal(err)
		}
		if got := matchScenes(filterFixture, tc.studios, tc.performers, names); !reflect.DeepEqual(got, want) {
			t.Errorf("%v/%v: matchScenes = %s, filterScenes = %s", tc.studios, tc.performers, ids(got), ids(want))
		}
	}
	if got := matchScenes(filterFixture, []string{"nonexistent"}, nil, nil); len(got) != 0 {
		t.Errorf("no match should be empty, got %s", ids(got))
	}
	if _, err := filterScenes(filterFixture, []string{"nonexistent"}, nil, nil); err == nil {
		t.Error("filterScenes should still error on no match")
	}
}

func TestStashURLForPrefersOptionThenConfig(t *testing.T) {
	conf := &config.Config{Stash: config.StashConfig{URL: "http://127.0.0.1:9999", APIKey: "cfgkey"}}
	if got := stashURLFor(conf, stashOpts{}); got != "http://127.0.0.1:9999" {
		t.Errorf("config fallback = %q", got)
	}
	if got := stashURLFor(conf, stashOpts{url: "http://127.0.0.1:1"}); got != "http://127.0.0.1:1" {
		t.Errorf("option = %q", got)
	}
	if got := stashURLFor(nil, stashOpts{}); got != "" {
		t.Errorf("nil config = %q", got)
	}
	t.Setenv("FSS_STASH_API_KEY", "")
	if got := stashAPIKeyFor(conf, stashOpts{}); got != "cfgkey" {
		t.Errorf("api key from config = %q", got)
	}
	t.Setenv("FSS_STASH_API_KEY", "envkey")
	if got := stashAPIKeyFor(conf, stashOpts{}); got != "envkey" {
		t.Errorf("api key from env = %q", got)
	}
}

func TestLoadCreatorsFromFallsBackToConfigDir(t *testing.T) {
	cdir := t.TempDir()
	writeCreator := func(dir string) {
		yaml := "name: Someone\nstores:\n  - url: " + storeA + "\n  - url: " + storeB + "\n"
		if err := writeFile(filepath.Join(dir, "someone.yaml"), yaml); err != nil {
			t.Fatal(err)
		}
	}
	writeCreator(cdir)
	list, err := loadCreatorsFrom(&config.Config{CreatorsDir: cdir}, "")
	if err != nil || len(list) != 1 {
		t.Fatalf("config dir: %v, %v", list, err)
	}
	list, err = loadCreatorsFrom(&config.Config{CreatorsDir: t.TempDir()}, cdir)
	if err != nil || len(list) != 1 {
		t.Fatalf("explicit dir wins: %v, %v", list, err)
	}
}

func writeFile(path, content string) error { return os.WriteFile(path, []byte(content), 0o600) }
