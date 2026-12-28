package coedutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func catalogJSON(site string, page int, next string, sets ...string) string {
	return fmt.Sprintf(`{"contract":"cms.public-catalog.v1","site":{"key":%q},"catalog":{"total":3,"sets":[%s]},"pagination":{"page":%d,"limit":48,"pages":2,"next_page":%s}}`,
		site, strings.Join(sets, ","), page, next)
}

func setJSON(id, title string) string {
	return fmt.Sprintf(`{"id":%q,"title":%q,"description":"About &amp; more","published_at_utc":"2026-12-18T07:00:00Z","thumbnail":null}`, id, title)
}

type catalogSite struct {
	srv   *httptest.Server
	pages map[string]string
	mu    sync.Mutex
	paths []string
}

func newCatalogSite(t *testing.T, pages map[string]string) *catalogSite {
	t.Helper()
	c := &catalogSite{pages: pages}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.paths = append(c.paths, r.URL.RequestURI())
		c.mu.Unlock()
		switch r.URL.Path {
		case "/cms-api.php":
			if body, ok := c.pages[r.URL.Query().Get("page")]; ok {
				_, _ = w.Write([]byte(body))
				return
			}
		case "/performer-credits/set_a.json":
			_, _ = w.Write([]byte(`{"models":[{"name":"Alice","slug":"alice"},{"name":" Rebeka Ruby ","slug":"rebeka"}]}`))
			return
		case "/performer-credits/set_c.json":
			w.WriteHeader(http.StatusForbidden)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *catalogSite) run(t *testing.T, cfg SiteConfig, opts scraper.ListOpts) (scenes []models.Scene, errs []error, stopped bool) {
	t.Helper()
	cfg.ID, cfg.Studio, cfg.SiteBase, cfg.Catalog = "eurocoeds", "Euro Coeds", c.srv.URL, true
	s := New(cfg)
	s.Client = c.srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://eurocoeds.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return scenes, errs, stopped
}

func twoPages() map[string]string {
	return map[string]string{
		"1": catalogJSON("eurocoeds", 1, "2", setJSON("set_a", "First"), setJSON("set_b", "Second")),
		// set_b again: a release added mid-walk shifts the pages.
		"2": catalogJSON("eurocoeds", 2, "null", setJSON("set_b", "Second"), setJSON("set_c", "Third")),
	}
}

func TestCatalogWalksToTheLastPage(t *testing.T) {
	c := newCatalogSite(t, twoPages())
	scenes, errs, _ := c.run(t, SiteConfig{}, scraper.ListOpts{})
	if len(errs) != 0 || len(scenes) != 3 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if want := []string{"/cms-api.php?limit=48&page=1", "/cms-api.php?limit=48&page=2"}; !slices.Equal(c.paths, want) {
		t.Errorf("requests = %v, want %v", c.paths, want)
	}
	sc := scenes[0]
	if sc.ID != "set_a" || sc.SiteID != "eurocoeds" || sc.Title != "First" || sc.Description != "About & more" {
		t.Errorf("scene = %+v", sc)
	}
	if sc.URL != c.srv.URL+"/catalog/set_a" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Thumbnail != c.srv.URL+"/cms-still.php?id=set_a&n=0000000000000000" {
		t.Errorf("Thumbnail = %q", sc.Thumbnail)
	}
	if sc.Date.Format("2006-01-02T15:04") != "2026-12-18T00:00" {
		t.Errorf("Date = %v", sc.Date)
	}
}

func TestCatalogScenePath(t *testing.T) {
	c := newCatalogSite(t, twoPages())
	scenes, _, _ := c.run(t, SiteConfig{ScenePath: "/content/"}, scraper.ListOpts{})
	if len(scenes) != 3 || scenes[0].URL != c.srv.URL+"/content/set_a" {
		t.Errorf("scenes = %+v", scenes)
	}
}

// A missing credits file means no credits; any other failure marks the scene.
func TestCatalogCredits(t *testing.T) {
	c := newCatalogSite(t, twoPages())
	scenes, errs, _ := c.run(t, SiteConfig{Credits: true}, scraper.ListOpts{})
	if len(scenes) != 3 || len(errs) != 0 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if !slices.Equal(scenes[0].Performers, []string{"Alice", "Rebeka Ruby"}) {
		t.Errorf("Performers = %v", scenes[0].Performers)
	}
	if scenes[1].DetailMissing || !scenes[2].DetailMissing {
		t.Errorf("DetailMissing = %v, %v; want only the 403 marked", scenes[1].DetailMissing, scenes[2].DetailMissing)
	}
}

func TestCatalogStopsAtKnownID(t *testing.T) {
	c := newCatalogSite(t, twoPages())
	scenes, errs, stopped := c.run(t, SiteConfig{Credits: true}, scraper.ListOpts{KnownIDs: map[string]bool{"set_b": true}})
	if len(errs) != 0 || !stopped || len(scenes) != 1 || scenes[0].ID != "set_a" {
		t.Errorf("scenes=%+v errs=%v stopped=%v", scenes, errs, stopped)
	}
	if slices.Contains(c.paths, "/performer-credits/set_b.json") || slices.Contains(c.paths, "/cms-api.php?limit=48&page=2") {
		t.Errorf("requests = %v, want none for the stored scene or page 2", c.paths)
	}
}

func TestUnusableCatalogPagesAreParseErrors(t *testing.T) {
	first := twoPages()["1"]
	cases := map[string]struct {
		pages  map[string]string
		scenes int
	}{
		"empty first page":    {map[string]string{"1": catalogJSON("eurocoeds", 1, "null")}, 0},
		"empty promised page": {map[string]string{"1": first, "2": catalogJSON("eurocoeds", 2, "null")}, 2},
		"other site":          {map[string]string{"1": catalogJSON("other", 1, "null", setJSON("set_a", "First"))}, 0},
		"not JSON":            {map[string]string{"1": "<html></html>"}, 0},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			scenes, errs, _ := newCatalogSite(t, tc.pages).run(t, SiteConfig{}, scraper.ListOpts{})
			if len(scenes) != tc.scenes || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
				t.Errorf("scenes=%d errs=%v, want %d and one parse error", len(scenes), errs, tc.scenes)
			}
		})
	}
}

func TestEmptyUpdateListingIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body>rebuilt</body></html>"))
	}))
	defer srv.Close()
	ch, _ := New(testConfig(srv.URL)).ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	var errs []error
	for r := range ch {
		if r.Kind == scraper.KindError {
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}
