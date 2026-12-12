package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

func scDay(s string) time.Time {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return d
}

func scPtr(t time.Time) *time.Time { return &t }

// scenesFixture spans two studios and covers zero dates, ties, tags and
// deleted scenes.
func scenesFixture() map[string][]models.Scene {
	mk := func(site, studio, id, title, date string, added string, tags ...string) models.Scene {
		sc := models.Scene{
			ID: id, SiteID: site, StudioURL: studio, Title: title, URL: studio + "/" + id,
			Description: "desc " + id, Tags: tags, Categories: []string{"cat"}, Preview: "p" + id,
			Performers: []string{"Jane"},
			ScrapedAt:  scDay("2025-06-01"),
		}
		if date != "" {
			sc.Date = scDay(date)
		}
		if added != "" {
			sc.FirstSeenAt = scDay(added)
		}
		return sc
	}
	a := "https://a.example.com"
	b := "https://b.example.com"
	s := map[string][]models.Scene{
		a: {
			mk("asite", a, "1", "Alpha One", "2025-01-10", "2025-02-01", "red", "blue"),
			mk("asite", a, "2", "alpha two", "2025-03-10", "2025-04-01", "Blue"),
			mk("asite", a, "3", "Undated", "", "2025-05-01"),
			mk("asite", a, "4", "Gone", "2024-12-01", "2025-01-01", "red"),
		},
		b: {
			mk("bsite", b, "1", "Beta", "2025-03-10", "2025-04-01", "green"),
			mk("bsite", b, "2", "Zed", "2025-02-02", "2025-03-01", "red"),
			mk("bsite", b, "3", "Removed Early", "2024-06-06", "2024-07-01"),
		},
	}
	s[a][3].DeletedAt = scPtr(scDay("2025-07-01"))
	s[b][2].DeletedAt = scPtr(scDay("2025-05-05"))
	return s
}

func flatScenesCfg(t *testing.T) (*config.Config, sourceOpts) {
	t.Helper()
	dir := t.TempDir()
	i := 0
	for url, sc := range scenesFixture() {
		i++
		writeScenesFile(t, dir, fmt.Sprintf("s%d.json", i), url, sc)
	}
	return &config.Config{OutDir: dir}, sourceOpts{dir: dir}
}

func dbScenesCfg(t *testing.T) (*config.Config, sourceOpts) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "s.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	for url, sc := range scenesFixture() {
		if err := db.UpsertStudio(store.KeyFor(url), models.Studio{URL: url, SiteID: sc[0].SiteID, AddedAt: scDay("2025-01-01")}); err != nil {
			t.Fatal(err)
		}
		if err := db.Save(store.KeyFor(url), sc); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	return &config.Config{OutDir: t.TempDir()}, sourceOpts{db: &path}
}

func runScenesCore(t *testing.T, c *config.Config, src sourceOpts, mut func(*scenesOpts)) scenesResult {
	t.Helper()
	o := scenesOpts{src: src, limit: 500}
	if mut != nil {
		mut(&o)
	}
	res, err := scenesCore(context.Background(), c, o)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func sceneKeys(res scenesResult) []string {
	var out []string
	for _, s := range res.Scenes {
		out = append(out, s.SiteID+"/"+s.ID)
	}
	return out
}

func eqStrs(a, b []string) bool { return strings.Join(a, ",") == strings.Join(b, ",") }

func TestScenesFlatSQLiteParity(t *testing.T) {
	fc, fs := flatScenesCfg(t)
	dc, ds := dbScenesCfg(t)
	for _, sortKey := range []string{"date", "added", "scraped", "removed", "title"} {
		for _, asc := range []bool{false, true} {
			mut := func(o *scenesOpts) { o.sort, o.asc, o.src.includeDeleted = sortKey, asc, true }
			f := runScenesCore(t, fc, fs, mut)
			d := runScenesCore(t, dc, ds, mut)
			if f.Total != 7 {
				t.Fatalf("flat total = %d, want 7", f.Total)
			}
			f.Source, d.Source = scenesSource{}, scenesSource{}
			fb, _ := json.Marshal(f)
			db, _ := json.Marshal(d)
			if !bytes.Equal(fb, db) {
				t.Errorf("sort=%s asc=%v: stores differ\nflat: %s\ndb:   %s", sortKey, asc, fb, db)
			}
		}
	}
}

func TestScenesOffsetsConcatenateToFullSet(t *testing.T) {
	for name, mk := range map[string]func(*testing.T) (*config.Config, sourceOpts){"flat": flatScenesCfg, "db": dbScenesCfg} {
		t.Run(name, func(t *testing.T) {
			c, src := mk(t)
			full := runScenesCore(t, c, src, func(o *scenesOpts) { o.src.includeDeleted = true })
			var got []string
			for off := 0; ; off += 2 {
				p := runScenesCore(t, c, src, func(o *scenesOpts) { o.src.includeDeleted, o.limit, o.offset = true, 2, off })
				got = append(got, sceneKeys(p)...)
				if p.Total != full.Total {
					t.Fatalf("total drifted: %d vs %d", p.Total, full.Total)
				}
				if !p.HasMore {
					break
				}
			}
			if !eqStrs(got, sceneKeys(full)) {
				t.Errorf("paged %v != full %v", got, sceneKeys(full))
			}
		})
	}
}

func TestScenesDefaultOrderAndZeroDatesLast(t *testing.T) {
	c, src := flatScenesCfg(t)
	res := runScenesCore(t, c, src, nil)
	// 2025-03-10 ties break on siteId, then the undated scene is last.
	want := []string{"asite/2", "bsite/1", "bsite/2", "asite/1", "asite/3"}
	if !eqStrs(sceneKeys(res), want) {
		t.Errorf("desc = %v, want %v", sceneKeys(res), want)
	}
	asc := runScenesCore(t, c, src, func(o *scenesOpts) { o.asc = true })
	want = []string{"asite/1", "bsite/2", "asite/2", "bsite/1", "asite/3"}
	if !eqStrs(sceneKeys(asc), want) {
		t.Errorf("asc = %v, want %v", sceneKeys(asc), want)
	}
}

func TestScenesFilters(t *testing.T) {
	c, src := flatScenesCfg(t)
	cases := []struct {
		name string
		mut  func(*scenesOpts)
		want []string // sorted keys
	}{
		{"title", func(o *scenesOpts) { o.title = "ALPHA" }, []string{"asite/1", "asite/2"}},
		{"tag any", func(o *scenesOpts) { o.tags = []string{"green", "BLUE"} }, []string{"asite/1", "asite/2", "bsite/1"}},
		{"site", func(o *scenesOpts) { o.site = "BSITE" }, []string{"bsite/1", "bsite/2"}},
		{"since", func(o *scenesOpts) { o.since = "2025-03-10" }, []string{"asite/2", "bsite/1"}},
		{"until plain day inclusive", func(o *scenesOpts) { o.until = "2025-02-02" }, []string{"asite/1", "bsite/2"}},
		{"until rfc3339", func(o *scenesOpts) { o.until = "2025-02-02T00:00:00Z" }, []string{"asite/1", "bsite/2"}},
		{"added-since", func(o *scenesOpts) { o.addedSince = "2025-04-01" }, []string{"asite/2", "asite/3", "bsite/1"}},
		{"from-studio", func(o *scenesOpts) { o.src.studios = []string{"https://b.example.com"} }, []string{"bsite/1", "bsite/2"}},
		{"from-performer", func(o *scenesOpts) { o.src.performers = []string{"nobody"} }, nil},
		{"include-deleted", func(o *scenesOpts) { o.src.includeDeleted = true }, []string{"asite/1", "asite/2", "asite/3", "asite/4", "bsite/1", "bsite/2", "bsite/3"}},
		{"only-deleted", func(o *scenesOpts) { o.onlyDeleted = true }, []string{"asite/4", "bsite/3"}},
		{"removed-since implies only-deleted", func(o *scenesOpts) { o.removedSince = "2025-06-01" }, []string{"asite/4"}},
		{"only-deleted wins over include", func(o *scenesOpts) { o.onlyDeleted, o.src.includeDeleted = true, true }, []string{"asite/4", "bsite/3"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := runScenesCore(t, c, src, tc.mut)
			got := sceneKeys(res)
			sortStrings(got)
			if !eqStrs(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
			if res.Total != len(tc.want) || res.Count != len(tc.want) || res.HasMore {
				t.Errorf("counts = %d/%d/%v", res.Total, res.Count, res.HasMore)
			}
			if res.Scenes == nil {
				t.Error("scenes must be a non-nil slice")
			}
		})
	}
}

func sortStrings(s []string) {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
}

func TestScenesSortRemovedAndTitle(t *testing.T) {
	c, src := flatScenesCfg(t)
	res := runScenesCore(t, c, src, func(o *scenesOpts) { o.src.includeDeleted, o.sort = true, "removed" })
	if got := sceneKeys(res)[:2]; !eqStrs(got, []string{"asite/4", "bsite/3"}) {
		t.Errorf("removed desc head = %v", got)
	}
	res = runScenesCore(t, c, src, func(o *scenesOpts) { o.sort, o.asc = "title", true })
	if got := sceneKeys(res); !eqStrs(got, []string{"asite/1", "asite/2", "bsite/1", "asite/3", "bsite/2"}) {
		t.Errorf("title asc = %v", got)
	}
}

func TestScenesZeroMatchesIsOK(t *testing.T) {
	c, src := flatScenesCfg(t)
	res := runScenesCore(t, c, src, func(o *scenesOpts) { o.title = "no such title" })
	if res.Total != 0 || res.Count != 0 || res.HasMore || len(res.Scenes) != 0 {
		t.Errorf("res = %+v", res)
	}
	empty := t.TempDir()
	res = runScenesCore(t, &config.Config{OutDir: empty}, sourceOpts{dir: empty}, nil)
	if res.Total != 0 || res.Scenes == nil {
		t.Errorf("empty dir: %+v", res)
	}
}

func TestScenesInvalidArgs(t *testing.T) {
	c, src := flatScenesCfg(t)
	for name, mut := range map[string]func(*scenesOpts){
		"limit over cap": func(o *scenesOpts) { o.limit = 501 },
		"negative limit": func(o *scenesOpts) { o.limit = -1 },
		"negative off":   func(o *scenesOpts) { o.offset = -1 },
		"bad sort":       func(o *scenesOpts) { o.sort = "nope" },
		"bad since":      func(o *scenesOpts) { o.since = "yesterday" },
		"bad until":      func(o *scenesOpts) { o.until = "2025-13-01" },
		"bad added":      func(o *scenesOpts) { o.addedSince = "x" },
		"bad removed":    func(o *scenesOpts) { o.removedSince = "x" },
	} {
		t.Run(name, func(t *testing.T) {
			o := scenesOpts{src: src}
			mut(&o)
			_, err := scenesCore(context.Background(), c, o)
			if err == nil {
				t.Fatal("want error")
			}
			if je := toJSONError(err); je.Code != codeInvalidArgs {
				t.Errorf("code = %q (%v)", je.Code, err)
			}
		})
	}
	// 500 itself is allowed.
	runScenesCore(t, c, src, func(o *scenesOpts) { o.limit = 500 })
}

func TestScenesDefaultLimit(t *testing.T) {
	c, src := flatScenesCfg(t)
	res, err := scenesCore(context.Background(), c, scenesOpts{src: src})
	if err != nil || res.Limit != 50 {
		t.Errorf("limit = %d, err = %v", res.Limit, err)
	}
}

func TestScenesBrief(t *testing.T) {
	c, src := flatScenesCfg(t)
	full := runScenesCore(t, c, src, nil)
	brief := runScenesCore(t, c, src, func(o *scenesOpts) { o.brief = true })
	if full.Scenes[0].Description == "" || len(full.Scenes[0].Categories) == 0 {
		t.Fatal("fixture lost its fields")
	}
	for _, s := range brief.Scenes {
		if s.Description != "" || s.PriceHistory != nil || s.Tags != nil || s.Categories != nil || s.Preview != "" {
			t.Errorf("not brief: %+v", s)
		}
		if s.Title == "" || s.URL == "" || len(s.Performers) == 0 {
			t.Errorf("brief dropped core fields: %+v", s)
		}
	}
}

func scenesCmdFixture(t *testing.T, dir, format string, extra ...string) (*bytes.Buffer, error) {
	t.Helper()
	c := cloneFlagsCmd(t, scenesCmd)
	setFlag(t, c, "dir", dir)
	setFlag(t, c, "format", format)
	for i := 0; i+1 < len(extra); i += 2 {
		setFlag(t, c, extra[i], extra[i+1])
	}
	var out bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&bytes.Buffer{})
	c.SetContext(context.Background())
	withCfg(t, &config.Config{OutDir: dir})
	return &out, runScenes(c, nil)
}

func TestScenesTextOutput(t *testing.T) {
	_, src := flatScenesCfg(t)
	out, err := scenesCmdFixture(t, src.dir, "text", "limit", "2")
	if err != nil {
		t.Fatal(err)
	}
	want := "2025-03-10  asite  alpha two  https://a.example.com/2\n" +
		"2025-03-10  bsite  Beta  https://b.example.com/1\n" +
		"2 of 5\n"
	if out.String() != want {
		t.Errorf("text =\n%s\nwant\n%s", out.String(), want)
	}
	undated, err := scenesCmdFixture(t, src.dir, "text", "title", "Undated")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(undated.String(), "-  asite  Undated") {
		t.Errorf("undated line = %q", undated.String())
	}
}

func TestScenesJSONEnvelope(t *testing.T) {
	_, src := flatScenesCfg(t)
	out, err := scenesCmdFixture(t, src.dir, "json", "limit", "2", "offset", "1", "brief", "true")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		FormatVersion int    `json:"formatVersion"`
		Command       string `json:"command"`
		OK            bool   `json:"ok"`
		Error         any    `json:"error"`
		Result        struct {
			Source  map[string]string `json:"source"`
			Total   int               `json:"total"`
			Offset  int               `json:"offset"`
			Limit   int               `json:"limit"`
			Count   int               `json:"count"`
			HasMore bool              `json:"hasMore"`
			Scenes  []models.Scene    `json:"scenes"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &env); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r := env.Result
	if env.Command != "scenes" || !env.OK || env.Error != nil {
		t.Errorf("envelope = %+v", env)
	}
	if r.Source["kind"] != "json" || r.Source["path"] != src.dir {
		t.Errorf("source = %v", r.Source)
	}
	if r.Total != 5 || r.Offset != 1 || r.Limit != 2 || r.Count != 2 || !r.HasMore || len(r.Scenes) != 2 {
		t.Errorf("result = %+v", r)
	}

	bad, err := scenesCmdFixture(t, src.dir, "json", "sort", "nope")
	if err == nil {
		t.Fatal("want error")
	}
	if !strings.Contains(bad.String(), `"code": "invalid_args"`) && !strings.Contains(bad.String(), `"code":"invalid_args"`) {
		t.Errorf("error envelope = %s", bad)
	}
}

func TestScenesMissingFirstSeenAtAgreesAcrossStores(t *testing.T) {
	fixture := func() map[string][]models.Scene {
		fx := scenesFixture()
		for _, scs := range fx {
			for i := range scs {
				scs[i].FirstSeenAt = time.Time{}
				scs[i].ScrapedAt = scDay("2025-01-01").AddDate(0, 0, i*40)
			}
		}
		return fx
	}
	dir := t.TempDir()
	n := 0
	for url, sc := range fixture() {
		n++
		writeScenesFile(t, dir, fmt.Sprintf("m%d.json", n), url, sc)
	}
	fc, fs := &config.Config{OutDir: dir}, sourceOpts{dir: dir}

	path := filepath.Join(t.TempDir(), "m.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	for url, sc := range fixture() {
		if err := db.UpsertStudio(store.KeyFor(url), models.Studio{URL: url, SiteID: sc[0].SiteID, AddedAt: scDay("2025-01-01")}); err != nil {
			t.Fatal(err)
		}
		if err := db.Save(store.KeyFor(url), sc); err != nil {
			t.Fatal(err)
		}
	}
	_ = db.Close()
	dc, ds := &config.Config{OutDir: t.TempDir()}, sourceOpts{db: &path}

	for name, mut := range map[string]func(*scenesOpts){
		"sort added":       func(o *scenesOpts) { o.sort = "added" },
		"sort added asc":   func(o *scenesOpts) { o.sort, o.asc = "added", true },
		"added-since":      func(o *scenesOpts) { o.addedSince = "2025-02-01" },
		"added-since sort": func(o *scenesOpts) { o.addedSince, o.sort = "2025-02-01", "added" },
	} {
		f := runScenesCore(t, fc, fs, mut)
		d := runScenesCore(t, dc, ds, mut)
		if len(f.Scenes) == 0 {
			t.Errorf("%s: empty result", name)
		}
		if !eqStrs(sceneKeys(f), sceneKeys(d)) {
			t.Errorf("%s: flat %v != sqlite %v", name, sceneKeys(f), sceneKeys(d))
		}
		for i := range f.Scenes {
			if !f.Scenes[i].FirstSeenAt.Equal(d.Scenes[i].FirstSeenAt) {
				t.Errorf("%s: firstSeenAt differs for %s", name, f.Scenes[i].ID)
			}
		}
	}
}

func TestScenesLimitMessageMatchesBehaviour(t *testing.T) {
	_, err := scenesCore(context.Background(), &config.Config{}, scenesOpts{limit: -1})
	if err == nil || !strings.Contains(err.Error(), "0 (the default, 50) or between 1 and 500") {
		t.Errorf("message: %v", err)
	}
}
