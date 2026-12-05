package cmd

import (
	"context"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// paginatingScraper serves fixed pages through scraper.Paginate, so the
// early-stop behaves as it does for a real scraper.
type paginatingScraper struct{ pages [][]models.Scene }

func (p *paginatingScraper) ID() string             { return "g3" }
func (p *paginatingScraper) Patterns() []string     { return nil }
func (p *paginatingScraper) MatchesURL(string) bool { return true }
func (p *paginatingScraper) ListScenes(ctx context.Context, _ string, o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		scraper.Paginate(ctx, o, "g3", out, func(_ context.Context, page int) (scraper.PageResult, error) {
			if page > len(p.pages) {
				return scraper.PageResult{}, nil
			}
			return scraper.PageResult{Scenes: p.pages[page-1], Done: page == len(p.pages)}, nil
		})
	}()
	return out, nil
}

func g3Scene(url, id, site string) models.Scene {
	return models.Scene{ID: id, SiteID: site, StudioURL: url, Title: id + site, URL: "u/" + id + site, ScrapedAt: time.Now().UTC()}
}

// A-16/G-3: the same ID under two SiteIDs. A new scene on site b whose ID is
// stored for site a must be collected, and the walk must not stop at it.
func TestScrapeIncremental_multiSiteIDCollision(t *testing.T) {
	const url = "https://example.com/g3c"
	st := store.NewFlat(t.TempDir(), []string{"json"})
	if err := st.Save(store.KeyFor(url), []models.Scene{g3Scene(url, "1", "a"), g3Scene(url, "2", "b")}); err != nil {
		t.Fatal(err)
	}
	sc := &paginatingScraper{pages: [][]models.Scene{{g3Scene(url, "1", "b")}, {g3Scene(url, "9", "b")}}}
	got, cov, err := scrapeIncremental(context.Background(), sc, st, url, scraper.ListOpts{Workers: 1}, true, sceneOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Errorf("got %d scenes, want 4 (both new b scenes collected)", len(got))
	}
	if cov.stoppedEarly || cov.fresh != 2 || cov.stored != 2 {
		t.Errorf("coverage = %+v, want a complete walk with 2 fresh of 2 stored", cov)
	}
}

// Single-site behaviour is unchanged: a stored ID still ends the walk.
func TestScrapeIncremental_singleSiteStopsEarly(t *testing.T) {
	const url = "https://example.com/g3d"
	st := store.NewFlat(t.TempDir(), []string{"json"})
	if err := st.Save(store.KeyFor(url), []models.Scene{g3Scene(url, "2", "a")}); err != nil {
		t.Fatal(err)
	}
	sc := &paginatingScraper{pages: [][]models.Scene{{g3Scene(url, "3", "a"), g3Scene(url, "2", "a")}, {g3Scene(url, "1", "a")}}}
	got, cov, err := scrapeIncremental(context.Background(), sc, st, url, scraper.ListOpts{Workers: 1}, true, sceneOverrides{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !cov.stoppedEarly {
		t.Errorf("got %d scenes stoppedEarly=%v, want 2 and true", len(got), cov.stoppedEarly)
	}
}

// A studio whose live scenes share one SiteID keeps the early-stop hint, even
// when a soft-deleted scene carries another site; two live sites get none.
func TestScrapeIncremental_knownIDsBySiteCount(t *testing.T) {
	now := time.Now().UTC()
	cases := []struct {
		name  string
		in    []models.Scene
		known int
	}{
		{"single site, deleted other", []models.Scene{g3Scene("u", "1", "a"), func() models.Scene { s := g3Scene("u", "2", "b"); s.DeletedAt = &now; return s }()}, 1},
		{"two live sites", []models.Scene{g3Scene("u", "1", "a"), g3Scene("u", "2", "b")}, 0},
	}
	for i, c := range cases {
		url := "https://example.com/g3e" + string(rune('a'+i))
		st := store.NewFlat(t.TempDir(), []string{"json"})
		for j := range c.in {
			c.in[j].StudioURL = url
		}
		if err := st.Save(store.KeyFor(url), c.in); err != nil {
			t.Fatal(err)
		}
		sc := &knownCapture{}
		if _, _, err := scrapeIncremental(context.Background(), sc, st, url, scraper.ListOpts{Workers: 1}, true, sceneOverrides{}); err != nil {
			t.Fatal(err)
		}
		if len(sc.known) != c.known {
			t.Errorf("%s: KnownIDs = %v, want %d entries", c.name, sc.known, c.known)
		}
	}
}
