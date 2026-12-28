package fanseven

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func collectCreators(t *testing.T, s *Scraper) (urls []string, errs []error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	ch, err := s.ListCreators(ctx, scraper.DirectoryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		if r.Err != nil {
			errs = append(errs, r.Err)
			continue
		}
		urls = append(urls, r.URL)
	}
	return urls, errs
}

// testdata/directory holds the live sitemap index and creators-0.xml (fetched
// 2026-12-13), trimmed to 29 of its 4,500 entries. Replay fails any other
// request, so this also pins that the contents sitemaps are not read.
func TestListCreatorsFromLiveSitemaps(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/directory")
	s := New()
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(urls) != 29 {
		t.Errorf("got %d creators, want 29", len(urls))
	}
	for _, u := range urls {
		if !s.MatchesURL(u) || s.PreferredStudioURL(u) != u {
			t.Errorf("%q is not in the form the scraper stores under", u)
		}
	}
	for _, want := range []string{
		"https://fanseven.com/en/creator/dirtytina",
		"https://fanseven.com/en/creator/curvytattooredhead",
	} {
		if !slices.Contains(urls, want) {
			t.Errorf("missing %s", want)
		}
	}
	rt.AssertAllUsed()
}

func sitemapSite(t *testing.T, bodies map[string]string) *httptest.Server {
	t.Helper()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "HOST", ts.URL)))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func dirScraper(ts *httptest.Server) *Scraper {
	s := New()
	s.Client = ts.Client()
	s.siteBase = ts.URL
	return s
}

const indexXML = `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<sitemap><loc>HOST/sitemaps/static.xml</loc></sitemap>
<sitemap><loc>HOST/sitemaps/creators-0.xml</loc></sitemap>
<sitemap><loc>HOST/sitemaps/creators-1.xml</loc></sitemap>
<sitemap><loc>HOST/sitemaps/contents-0.xml</loc></sitemap>
</sitemapindex>`

func urlset(locs ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
	for _, l := range locs {
		b.WriteString("<url><loc>" + l + "</loc></url>")
	}
	b.WriteString("</urlset>")
	return b.String()
}

func TestListCreatorsFollowsEveryCreatorsFileOnce(t *testing.T) {
	ts := sitemapSite(t, map[string]string{
		"/sitemap.xml":             indexXML,
		"/sitemaps/creators-0.xml": urlset("HOST/de/creator/Alice", "HOST/en/creator/alice", "HOST/de/creators", "https://elsewhere.example/de/creator/x"),
		"/sitemaps/creators-1.xml": urlset("HOST/de/creator/bob"),
		"/sitemaps/contents-0.xml": urlset("HOST/de/creator/never"),
	})
	urls, errs := collectCreators(t, dirScraper(ts))
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	want := []string{"https://fanseven.com/en/creator/alice", "https://fanseven.com/en/creator/bob"}
	if !slices.Equal(urls, want) {
		t.Errorf("urls = %v, want %v", urls, want)
	}
}

func TestListCreatorsEmptyFileIsAnError(t *testing.T) {
	ts := sitemapSite(t, map[string]string{
		"/sitemap.xml":             indexXML,
		"/sitemaps/creators-0.xml": urlset("HOST/de/creator/alice"),
		"/sitemaps/creators-1.xml": urlset(),
	})
	_, errs := collectCreators(t, dirScraper(ts))
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "incomplete") {
		t.Errorf("errs = %v, want one incomplete-list error", errs)
	}
}

func TestListCreatorsNoCreatorsFileIsAnError(t *testing.T) {
	ts := sitemapSite(t, map[string]string{
		"/sitemap.xml": `<?xml version="1.0"?><sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>HOST/sitemaps/static.xml</loc></sitemap></sitemapindex>`,
	})
	_, errs := collectCreators(t, dirScraper(ts))
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one ParseError", errs)
	}
}

func TestMatchesRootURL(t *testing.T) {
	s := New()
	for u, want := range map[string]bool{
		"https://fanseven.com":                      true,
		"https://www.fanseven.com/":                 true,
		"fanseven.com":                              true,
		"https://fanseven.com/de":                   true,
		"https://fanseven.com/en/":                  true,
		"https://fanseven.com/en/creators":          false,
		"https://fanseven.com/en/creator/dirtytina": false,
	} {
		if got := s.MatchesRootURL(u); got != want {
			t.Errorf("MatchesRootURL(%q) = %v, want %v", u, got, want)
		}
		if want && s.MatchesURL(u) {
			t.Errorf("MatchesURL claims the root %q", u)
		}
	}
}

func TestStudioIdentity(t *testing.T) {
	s := New()
	for u, want := range map[string]string{
		"https://fanseven.com/en/creator/dirtytina":      "fanseven/dirtytina",
		"https://www.fanseven.com/de/creator/DirtyTina/": "fanseven/dirtytina",
		"https://fanseven.com/creator/dirtytina":         "fanseven/dirtytina",
		"https://fanseven.com/en/creators":               "",
	} {
		if got := s.StudioIdentity(u); got != want {
			t.Errorf("StudioIdentity(%q) = %q, want %q", u, got, want)
		}
	}
}

// A marketplace run hands one pacer from creator to creator, so each
// creator's first request waits its turn too.
func TestEveryRequestTakesAPacerSlot(t *testing.T) {
	items := loadFixture(t)
	var hits testutil.RequestCounter
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Hit()
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(items)})
	}))
	defer ts.Close()
	s := testScraper(ts, 10)
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		for range 2 {
			ch, err := s.ListScenes(ctx, studioURL, scraper.ListOpts{Delay: 150 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			if errs := testutil.Drain(ch); len(errs) > 0 {
				t.Fatal(errs)
			}
		}
	})
}
