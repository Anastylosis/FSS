package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// dupIdentScraper serves ident.example.com/studio/<id>/<slug>, one studio per id.
type dupIdentScraper struct{}

func (dupIdentScraper) ID() string         { return "dupident" }
func (dupIdentScraper) Patterns() []string { return nil }
func (dupIdentScraper) MatchesURL(u string) bool {
	return strings.Contains(u, "ident.example.com/studio/")
}
func (dupIdentScraper) ListScenes(context.Context, string, scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	return nil, fmt.Errorf("not used")
}
func (dupIdentScraper) StudioIdentity(u string) string {
	_, rest, ok := strings.Cut(u, "/studio/")
	if !ok {
		return ""
	}
	id, _, _ := strings.Cut(rest, "/")
	return id
}

var registerDupIdent sync.Once

// dupDB is a database whose studios are given as url -> scene IDs under siteID.
type dupStudio struct {
	url, site string
	ids       []string
	last      time.Time
}

func dupIDs(prefix string, from, to int) []string {
	var out []string
	for i := from; i < to; i++ {
		out = append(out, fmt.Sprintf("%s%d", prefix, i))
	}
	return out
}

func dupDB(t *testing.T, studios ...dupStudio) *config.Config {
	t.Helper()
	registerDupIdent.Do(func() { scraper.Register(dupIdentScraper{}) })
	path := filepath.Join(t.TempDir(), "fss.db")
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, s := range studios {
		var scenes []models.Scene
		for _, id := range s.ids {
			scenes = append(scenes, models.Scene{ID: id, SiteID: s.site, Title: "t" + id, URL: s.url + "/" + id, ScrapedAt: s.last, FirstSeenAt: s.last})
		}
		key := store.KeyFor(s.url)
		if err := db.Save(key, scenes); err != nil {
			t.Fatal(err)
		}
		last := s.last
		if err := db.UpsertStudio(key, models.Studio{SiteID: s.site, Name: "n", AddedAt: s.last, LastScrapedAt: &last}); err != nil {
			t.Fatal(err)
		}
	}
	return &config.Config{OutDir: t.TempDir(), DB: &path}
}

func dupCheck(t *testing.T, c *config.Config) (doctorCheck, bool, string) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var sb strings.Builder
	res := doctorCore(ctx, c, doctorOpts{w: &sb})
	for _, ch := range res.Checks {
		if ch.Name == "studios stored twice" {
			if ch.Status != statusWarn || !ch.OK {
				t.Errorf("status = %q ok=%v", ch.Status, ch.OK)
			}
			return ch, true, sb.String()
		}
	}
	return doctorCheck{}, false, sb.String()
}

var dupDay = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

func TestDoctorDuplicatesByIdentity(t *testing.T) {
	c := dupDB(t,
		dupStudio{"https://ident.example.com/studio/123/old-name", "dupident", dupIDs("a", 0, 3), dupDay},
		dupStudio{"https://ident.example.com/studio/123/new-name", "dupident", dupIDs("b", 0, 2), dupDay.AddDate(0, 0, 3)},
		dupStudio{"https://ident.example.com/studio/456/other", "dupident", dupIDs("c", 0, 2), dupDay},
	)
	ch, found, text := dupCheck(t, c)
	if !found || len(ch.Duplicates) != 1 {
		t.Fatalf("found=%v %+v", found, ch.Duplicates)
	}
	d := ch.Duplicates[0]
	if d.Reason != "identity" || d.Shared != 0 || len(d.URLs) != 2 || !strings.HasSuffix(d.URLs[0], "/new-name") {
		t.Errorf("%+v", d)
	}
	if !strings.Contains(text, "studios stored twice   warn") || !strings.Contains(text, "fss forget <url>") || strings.Contains(text, "other (") {
		t.Errorf("text:\n%s", text)
	}
}

func TestDoctorDuplicatesByScenes(t *testing.T) {
	// 100 scenes vs 95 of them: both sides share at least 90%.
	c := dupDB(t,
		dupStudio{"https://scenes.example.com/a", "s", dupIDs("x", 0, 100), dupDay},
		dupStudio{"https://www.scenes.example.com/a2", "s", dupIDs("x", 5, 100), dupDay},
	)
	ch, found, _ := dupCheck(t, c)
	if !found || len(ch.Duplicates) != 1 || ch.Duplicates[0].Reason != "scenes" || ch.Duplicates[0].Shared != 95 || len(ch.Duplicates[0].URLs) != 2 {
		t.Fatalf("found=%v %+v", found, ch.Duplicates)
	}
}

func TestDoctorDuplicatesDeliberatelyNotFlagged(t *testing.T) {
	for name, studios := range map[string][]dupStudio{
		"model page subset of the listing": {
			{"https://h.example.com/studio", "s", dupIDs("x", 0, 100), dupDay},
			{"https://h.example.com/model/m", "s", dupIDs("x", 0, 10), dupDay},
		},
		"disjoint studios on one host": {
			{"https://h.example.com/a", "s", dupIDs("x", 0, 50), dupDay},
			{"https://h.example.com/b", "s", dupIDs("y", 0, 50), dupDay},
		},
		"same ids under different site ids": {
			{"https://h.example.com/a", "s1", dupIDs("x", 0, 50), dupDay},
			{"https://h.example.com/b", "s2", dupIDs("x", 0, 50), dupDay},
		},
		"two hosts": {
			{"https://h1.example.com/a", "s", dupIDs("x", 0, 50), dupDay},
			{"https://h2.example.com/a", "s", dupIDs("x", 0, 50), dupDay},
		},
		"under five scenes": {
			{"https://h.example.com/a", "s", dupIDs("x", 0, 4), dupDay},
			{"https://h.example.com/b", "s", dupIDs("x", 0, 4), dupDay},
		},
		"89 percent overlap": {
			{"https://h.example.com/a", "s", dupIDs("x", 0, 100), dupDay},
			{"https://h.example.com/b", "s", append(dupIDs("x", 0, 89), dupIDs("y", 0, 11)...), dupDay},
		},
	} {
		t.Run(name, func(t *testing.T) {
			if ch, found, _ := dupCheck(t, dupDB(t, studios...)); found {
				t.Errorf("flagged: %+v", ch.Duplicates)
			}
		})
	}
}

func TestDoctorDuplicatesIgnoreDeletedScenesAndForgottenStudios(t *testing.T) {
	c := dupDB(t,
		dupStudio{"https://h.example.com/a", "s", dupIDs("x", 0, 20), dupDay},
		dupStudio{"https://h.example.com/b", "s", dupIDs("x", 0, 20), dupDay},
	)
	path, _ := c.DBSetting()
	db, err := store.NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.MarkDeleted(store.KeyFor("https://h.example.com/b"), "s", dupIDs("x", 0, 15)); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if ch, found, _ := dupCheck(t, c); found { // b is left with 5 live scenes against a's 20
		t.Errorf("soft-deleted scenes counted: %+v", ch.Duplicates)
	}

	c = dupDB(t,
		dupStudio{"https://h.example.com/a", "s", dupIDs("x", 0, 20), dupDay},
		dupStudio{"https://h.example.com/b", "s", dupIDs("x", 0, 20), dupDay},
	)
	path, _ = c.DBSetting()
	db, _ = store.NewSQLite(path)
	if err := db.Forget(store.KeyFor("https://h.example.com/b")); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if ch, found, _ := dupCheck(t, c); found {
		t.Errorf("forgotten studio listed: %+v", ch.Duplicates)
	}
}

func TestDoctorDuplicatesNeverFailTheExitCode(t *testing.T) {
	c := dupDB(t,
		dupStudio{"https://ident.example.com/studio/1/a", "dupident", dupIDs("a", 0, 2), dupDay},
		dupStudio{"https://ident.example.com/studio/1/b", "dupident", dupIDs("a", 0, 2), dupDay},
	)
	path, _ := c.DBSetting()
	for _, args := range [][]string{nil, {"--format", "json"}} {
		out, err := doctorRun(t, "db: "+path+"\nout_dir: "+t.TempDir()+"\n", args...)
		if err != nil || !strings.Contains(out, "studios stored twice") {
			t.Errorf("%v: err=%v\n%s", args, err, out)
		}
	}
}

func TestDoctorDuplicatesEmptyAndFlat(t *testing.T) {
	if _, found, _ := dupCheck(t, dupDB(t)); found {
		t.Error("an empty database reported duplicates")
	}
	if _, found, _ := dupCheck(t, &config.Config{OutDir: t.TempDir()}); found {
		t.Error("the flat store reported duplicates")
	}
}

func TestDoctorDuplicatesListsEveryGroupInJSON(t *testing.T) {
	var studios []dupStudio
	const n = maxFlagsShown + 2
	for i := 0; i < n; i++ {
		studios = append(studios,
			dupStudio{fmt.Sprintf("https://ident.example.com/studio/%02d/a", i), "dupident", dupIDs("a", 0, 1), dupDay},
			dupStudio{fmt.Sprintf("https://ident.example.com/studio/%02d/b", i), "dupident", dupIDs("b", 0, 1), dupDay})
	}
	ch, _, _ := dupCheck(t, dupDB(t, studios...))
	if len(ch.Duplicates) != n || !strings.Contains(ch.Detail, "… and 2 more") {
		t.Errorf("%d groups; detail:\n%s", len(ch.Duplicates), ch.Detail)
	}
	b, _ := json.Marshal(ch.Duplicates[0])
	if string(b) != `{"reason":"identity","urls":["https://ident.example.com/studio/00/a","https://ident.example.com/studio/00/b"]}` {
		t.Errorf("%s", b)
	}
}

func TestDoctorDuplicatesGoldens(t *testing.T) {
	c := dupDB(t,
		dupStudio{"https://ident.example.com/studio/123/old-name", "dupident", dupIDs("a", 0, 3), dupDay},
		dupStudio{"https://ident.example.com/studio/123/new-name", "dupident", dupIDs("b", 0, 2), dupDay.AddDate(0, 0, 3)},
		dupStudio{"https://scenes.example.com/a", "s", dupIDs("x", 0, 100), dupDay},
		dupStudio{"https://scenes.example.com/a2", "s", dupIDs("x", 5, 100), dupDay},
	)
	ch, _, text := dupCheck(t, c)
	b, err := json.MarshalIndent(ch, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	checkGolden(t, "doctor_duplicates.json.golden", string(b)+"\n")
	_, from, _ := strings.Cut(text, "  studios stored twice")
	check, _, _ := strings.Cut(from, "  output directory")
	checkGolden(t, "doctor_duplicates.text.golden", "  studios stored twice"+check)
}
