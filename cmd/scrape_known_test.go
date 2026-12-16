package cmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type optsScraper struct{ opts scraper.ListOpts }

func (f *optsScraper) ID() string             { return "opts" }
func (f *optsScraper) Patterns() []string     { return nil }
func (f *optsScraper) MatchesURL(string) bool { return false }
func (f *optsScraper) ListScenes(_ context.Context, _ string, o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	f.opts = o
	ch := make(chan scraper.SceneResult)
	close(ch)
	return ch, nil
}

// A multi-site studio withholds the bare KnownIDs but still passes the keyed
// lookup, which only scrapers that tell sites apart consult.
func TestScrapeIncrementalPassesKnownScenes(t *testing.T) {
	const url = "https://example.com/known-scenes"
	now := time.Now().UTC()
	st := store.NewFlat(t.TempDir(), []string{"json"})
	if err := st.Save(store.KeyFor(url), []models.Scene{
		{ID: "5", SiteID: "a", Title: "A", URL: "u1", ScrapedAt: now},
		{ID: "6", SiteID: "b", Title: "B", URL: "u2", ScrapedAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	sc := &optsScraper{}
	var buf bytes.Buffer
	ctx := withRunIO(context.Background(), &buf, &buf, false, nil)
	if _, _, err := scrapeIncremental(ctx, sc, st, url, scraper.ListOpts{}, true, sceneOverrides{}); err != nil {
		t.Fatal(err)
	}
	o := sc.opts
	if o.KnownIDs != nil {
		t.Errorf("KnownIDs = %v, want withheld", o.KnownIDs)
	}
	if !o.Known("a", "5") || !o.Known("b", "6") || o.Known("b", "5") {
		t.Errorf("KnownScenes = %v", o.KnownScenes)
	}
}

func TestKnownLookups(t *testing.T) {
	now := time.Date(2026, 12, 7, 0, 0, 0, 0, time.UTC)
	deleted := now.Add(-time.Hour)
	key := func(site, id string) scraper.SceneKey { return scraper.SceneKey{SiteID: site, ID: id} }

	t.Run("single site", func(t *testing.T) {
		ids, keys, sites, retry := knownLookups([]models.Scene{
			{ID: "1", SiteID: "a"}, {ID: "2", SiteID: "a"},
			{ID: "3", SiteID: "b", DeletedAt: &deleted},
		}, now)
		if sites != 1 || retry != 0 || len(ids) != 2 || len(keys) != 2 || !keys[key("a", "1")] || keys[key("b", "3")] {
			t.Errorf("ids=%v keys=%v sites=%d retry=%d", ids, keys, sites, retry)
		}
	})
	t.Run("several sites", func(t *testing.T) {
		_, keys, sites, _ := knownLookups([]models.Scene{{ID: "5", SiteID: "a"}, {ID: "6", SiteID: "b"}}, now)
		if sites != 2 || !keys[key("a", "5")] || !keys[key("b", "6")] || keys[key("b", "5")] {
			t.Errorf("keys=%v sites=%d", keys, sites)
		}
	})
	t.Run("marked scene", func(t *testing.T) {
		fresh := models.Scene{ID: "7", SiteID: "a", DetailMissing: true, FirstSeenAt: now.Add(-24 * time.Hour)}
		stale := models.Scene{ID: "8", SiteID: "a", DetailMissing: true, FirstSeenAt: now.Add(-31 * 24 * time.Hour)}
		ids, keys, _, retry := knownLookups([]models.Scene{fresh, stale}, now)
		if retry != 1 || ids["7"] || keys[key("a", "7")] || !ids["8"] || !keys[key("a", "8")] {
			t.Errorf("ids=%v keys=%v retry=%d", ids, keys, retry)
		}
	})
}

// Only an incremental run may hand the scraper stored IDs: a full or refresh
// walk that stopped early would drop every scene it did not reach, with the
// collapse guards off.
func TestScrapeFullAndRefreshPassNoKnownLookups(t *testing.T) {
	now := time.Now().UTC()
	marked := models.Scene{ID: "7", SiteID: "a", Title: "M", URL: "u3", ScrapedAt: now, FirstSeenAt: now, DetailMissing: true}
	cases := map[string][]models.Scene{
		"single site": {{ID: "5", SiteID: "a", Title: "A", URL: "u1", ScrapedAt: now}, marked},
		"multi site":  {{ID: "5", SiteID: "a", Title: "A", URL: "u1", ScrapedAt: now}, {ID: "6", SiteID: "b", Title: "B", URL: "u2", ScrapedAt: now}, marked},
	}
	modes := map[string]func(context.Context, scraper.StudioScraper, store.Store, string, scraper.ListOpts, bool, sceneOverrides) ([]models.Scene, coverage, error){
		"full": scrapeAll, "refresh": scrapeRefresh,
	}
	for cname, scenes := range cases {
		for mname, run := range modes {
			t.Run(cname+"/"+mname, func(t *testing.T) {
				url := "https://example.com/no-known/" + strings.ReplaceAll(cname, " ", "-") + "/" + mname
				st := store.NewFlat(t.TempDir(), []string{"json"})
				if err := st.Save(store.KeyFor(url), scenes); err != nil {
					t.Fatal(err)
				}
				var codes []string
				ev := newRunEvents(func(typ string, _ bool, r any, _ *jsonError) {
					if w, ok := r.(scrapeWarningResult); ok && typ == lineWarning {
						codes = append(codes, w.Code)
					}
				}, nil)
				sc := &optsScraper{}
				var buf bytes.Buffer
				ctx := withRunIO(context.Background(), &buf, &buf, false, ev)
				if _, _, err := run(ctx, sc, st, url, scraper.ListOpts{}, true, sceneOverrides{}); err != nil {
					t.Fatal(err)
				}
				if sc.opts.KnownIDs != nil || sc.opts.KnownScenes != nil {
					t.Errorf("KnownIDs = %v, KnownScenes = %v, want both nil", sc.opts.KnownIDs, sc.opts.KnownScenes)
				}
				if strings.Contains(buf.String(), "stored scenes span") || strings.Contains(buf.String(), "retrying") || len(codes) != 0 {
					t.Errorf("output %q, warning codes %v: want no multi_site or detail_retry notice", buf.String(), codes)
				}
			})
		}
	}
}
