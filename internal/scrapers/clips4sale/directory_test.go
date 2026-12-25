package clips4sale

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/scraper"
)

func collectCreators(ctx context.Context, t *testing.T, s *Scraper) (urls []string, errs []error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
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
		if r.Empty {
			t.Errorf("%s marked Empty: the sitemaps give no definite signal", r.URL)
		}
		urls = append(urls, r.URL)
	}
	return urls, errs
}

// testdata/directory holds the live sitemap index (fetched 2026-12-08) cut to
// 8 of its 590 children, both studio sitemaps cut to 129 of their 15,393
// studios (with every locale copy of each, and the hreflang children kept on
// the first entry only), and clip sitemaps 1 and 3 cut to their first 100 clips
// (600 entries with the locale copies). The studios kept include the ones those
// clips belong to, so some clip entries name a studio already listed and 48 name
// a studio that only the clip sitemaps know. Replay fails any other request.
func TestListCreatorsFromLiveSitemaps(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/directory")
	s := New()
	urls, errs := collectCreators(context.Background(), t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(urls) != 177 {
		t.Fatalf("got %d creators, want 177 (129 from the studio sitemaps, 48 from the clip sitemaps only)", len(urls))
	}
	ids := map[string]bool{}
	for i, u := range urls {
		if !strings.HasPrefix(u, "https://www.clips4sale.com/studio/") || !s.MatchesURL(u) || s.MatchesRootURL(u) {
			t.Errorf("%q is not in a form the scraper accepts", u)
		}
		id := s.StudioIdentity(u)
		if ids[id] {
			t.Errorf("%s listed twice", id)
		}
		ids[id] = true
		if bare := strings.Count(u, "/") == 4; i >= 129 && !bare {
			t.Errorf("clip-only studio %q is not in the bare /studio/{id} form", u)
		}
	}
	for _, want := range []struct {
		at  int
		url string
	}{
		{0, "https://www.clips4sale.com/studio/412007/attack-on-masochist-man"},
		{129, "https://www.clips4sale.com/studio/534275"},
		{176, "https://www.clips4sale.com/studio/234947"},
	} {
		if urls[want.at] != want.url {
			t.Errorf("urls[%d] = %q, want %q", want.at, urls[want.at], want.url)
		}
	}
	for _, want := range []string{
		"https://www.clips4sale.com/studio/76787/76787-mistress-aleana-s-queendom", // digit-led slug
		"https://www.clips4sale.com/studio/70376/----24-7-slavery----",             // dash-led slug
		"https://www.clips4sale.com/studio/255713/18%2BandMILFs",                   // escaped slug kept escaped
		"https://www.clips4sale.com/studio/273213",                                 // all-digit slug: bare form
		"https://www.clips4sale.com/studio/245887",                                 // listed without a slug
	} {
		if !slices.Contains(urls[:129], want) {
			t.Errorf("%s not listed among the studio-sitemap studios", want)
		}
	}
	rt.AssertAllUsed()
}

func creatorSite(t *testing.T, bodies map[string]string) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var hits []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, r.URL.Path)
		mu.Unlock()
		body, ok := bodies[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "{base}", srv.URL)))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(hits)
	}
}

// The index lists the clip files first: the studio sitemaps are still read,
// and their studios sent, before any clip file.
const clipsFirstIndex = `<sitemapindex>
  <sitemap><loc>{base}/sitemap_core.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap_clips1.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap_clips2.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap_clips1.xml</loc></sitemap>
  <sitemap><loc>https://elsewhere.test/sitemap_clips9.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap_studios1.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap_studio_categories1.xml</loc></sitemap>
</sitemapindex>`

func studioEntry(id, slug string) string {
	e := "<url><loc>{base}/studio/" + id + "/" + slug + "</loc></url>"
	for _, l := range []string{"de", "fr", "pt", "es", "it"} {
		e += "<url><loc>{base}/" + l + "/studio/" + id + "/" + slug + "</loc></url>"
	}
	return e
}

func clipEntry(studio, clip string) string {
	e := "<url><loc>{base}/studio/" + studio + "/" + clip + "/some-clip</loc></url>"
	for _, l := range []string{"de", "fr"} {
		e += "<url><loc>{base}/" + l + "/studio/" + studio + "/" + clip + "/some-clip</loc></url>"
	}
	return e
}

func TestListCreatorsReadsStudioSitemapsFirstAndSendsEachStudioOnce(t *testing.T) {
	srv, hits := creatorSite(t, map[string]string{
		"/sitemap.xml": clipsFirstIndex,
		"/sitemap_clips1.xml": `<urlset>` + clipEntry("500", "35000001") + clipEntry("79", "35000002") +
			clipEntry("500", "35000003") + `<url><loc>https://elsewhere.test/studio/9/35000004/x</loc></url>` + `</urlset>`,
		"/sitemap_clips2.xml":   `<urlset>` + clipEntry("600", "35000005") + clipEntry("500", "35000006") + `</urlset>`,
		"/sitemap_studios1.xml": `<urlset>` + studioEntry("79", "silvercherrys") + studioEntry("12", "27321") + studioEntry("79", "silvercherrys") + `</urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	urls, errs := collectCreators(context.Background(), t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	want := []string{
		"https://www.clips4sale.com/studio/79/silvercherrys",
		"https://www.clips4sale.com/studio/12",
		"https://www.clips4sale.com/studio/500",
		"https://www.clips4sale.com/studio/600",
	}
	if !slices.Equal(urls, want) {
		t.Errorf("got %v, want %v", urls, want)
	}
	if got := hits(); !slices.Equal(got, []string{"/sitemap.xml", "/sitemap_studios1.xml", "/sitemap_clips1.xml", "/sitemap_clips2.xml"}) {
		t.Errorf("requests = %v, want the index, then the studio file, then each clip file once", got)
	}
}

// Every request, the index included, takes one slot of the run's pacer.
func TestListCreatorsTakesOnePacerSlotPerRequest(t *testing.T) {
	srv, hits := creatorSite(t, map[string]string{
		"/sitemap.xml":          clipsFirstIndex,
		"/sitemap_clips1.xml":   `<urlset>` + clipEntry("500", "35000001") + `</urlset>`,
		"/sitemap_clips2.xml":   `<urlset>` + clipEntry("600", "35000005") + `</urlset>`,
		"/sitemap_studios1.xml": `<urlset>` + studioEntry("79", "silvercherrys") + `</urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	const slot = 150 * time.Millisecond
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(slot))
	start := time.Now()
	urls, errs := collectCreators(ctx, t, s)
	elapsed := time.Since(start)
	if len(errs) > 0 || len(urls) != 3 {
		t.Fatalf("got %v and %v", urls, errs)
	}
	if n := len(hits()); n != 4 || elapsed < time.Duration(n-1)*slot {
		t.Errorf("%d requests in %v, want 4 spaced by at least %v", n, elapsed, slot)
	}
}

func TestListCreatorsReportsAnIncompleteList(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemap.xml":          clipsFirstIndex,
		"/sitemap_clips1.xml":   `<urlset>` + clipEntry("500", "35000001") + `</urlset>`,
		"/sitemap_studios1.xml": `<urlset>` + studioEntry("79", "silvercherrys") + `</urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	urls, errs := collectCreators(context.Background(), t, s)
	if !slices.Equal(urls, []string{"https://www.clips4sale.com/studio/79/silvercherrys", "https://www.clips4sale.com/studio/500"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") || !strings.Contains(errs[0].Error(), "sitemap_clips2.xml") {
		t.Errorf("errs = %v, want one naming the missing file", errs)
	}
}

func TestListCreatorsNeverReportsZeroCreators(t *testing.T) {
	for name, bodies := range map[string]map[string]string{
		"no studio file": {
			"/sitemap.xml":        `<sitemapindex><sitemap><loc>{base}/sitemap_clips1.xml</loc></sitemap></sitemapindex>`,
			"/sitemap_clips1.xml": `<urlset>` + clipEntry("500", "35000001") + `</urlset>`,
		},
		"no clip file": {
			"/sitemap.xml":          `<sitemapindex><sitemap><loc>{base}/sitemap_studios1.xml</loc></sitemap></sitemapindex>`,
			"/sitemap_studios1.xml": `<urlset>` + studioEntry("79", "silvercherrys") + `</urlset>`,
		},
		"empty files": {
			"/sitemap.xml":          `<sitemapindex><sitemap><loc>{base}/sitemap_studios1.xml</loc></sitemap><sitemap><loc>{base}/sitemap_clips1.xml</loc></sitemap></sitemapindex>`,
			"/sitemap_studios1.xml": `<urlset></urlset>`,
			"/sitemap_clips1.xml":   `<urlset></urlset>`,
		},
		"index is an HTML page": {
			"/sitemap.xml": `<!DOCTYPE html><html><body>Maintenance</body></html>`,
		},
		"no index": {},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := creatorSite(t, bodies)
			s := New()
			s.siteBase = srv.URL
			_, errs := collectCreators(context.Background(), t, s)
			if len(errs) != 1 {
				t.Errorf("got %v, want exactly one error", errs)
			}
		})
	}
}

func TestListCreatorsStopsOnCancel(t *testing.T) {
	httpx.ReplayFixtures(t, "testdata/directory")
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := New().ListCreators(ctx, scraper.DirectoryOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if r := <-ch; r.URL == "" {
		t.Fatalf("first result = %+v", r)
	}
	cancel()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case r, ok := <-ch:
			if !ok {
				return
			}
			if r.Err != nil {
				t.Fatalf("cancellation sent an error: %v", r.Err)
			}
		case <-deadline:
			t.Fatal("channel not closed after cancel")
		}
	}
}

func TestRootURLForms(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://clips4sale.com", "https://clips4sale.com/", "http://clips4sale.com/",
		"https://www.clips4sale.com", "https://www.clips4sale.com/", "clips4sale.com", "www.clips4sale.com/",
		"https://Clips4Sale.com/",
	} {
		if !s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = false", u)
		}
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true: the root must not be a studio", u)
		}
	}
	for _, u := range []string{
		"https://www.clips4sale.com/studio/79/silvercherrys", "https://www.clips4sale.com/studio/79",
		"https://www.clips4sale.com/de/", "https://www.clips4sale.com/?page=2",
		"https://notclips4sale.com/", "https://clips4sale.com.evil.test/",
	} {
		if s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = true", u)
		}
	}
	if s.SuggestedDelay() != 2*time.Second {
		t.Errorf("SuggestedDelay = %v", s.SuggestedDelay())
	}
}

func TestListCreatorsRecoversFromAPanic(t *testing.T) {
	s := New()
	s.client = nil
	urls, errs := collectCreators(context.Background(), t, s)
	if len(urls) != 0 || len(errs) != 1 {
		t.Errorf("got %v and %v, want exactly one error", urls, errs)
	}
}

// An empty clip or studio file is a file the site lost: the list is
// incomplete. A clip file naming only studios already seen is not empty.
func TestListCreatorsReportsAnEmptySitemapFile(t *testing.T) {
	for _, empty := range []string{"/sitemap_clips2.xml", "/sitemap_studios1.xml"} {
		t.Run(empty, func(t *testing.T) {
			bodies := map[string]string{
				"/sitemap.xml":          clipsFirstIndex,
				"/sitemap_clips1.xml":   `<urlset>` + clipEntry("500", "35000001") + `</urlset>`,
				"/sitemap_clips2.xml":   `<urlset>` + clipEntry("500", "35000002") + clipEntry("79", "35000003") + `</urlset>`,
				"/sitemap_studios1.xml": `<urlset>` + studioEntry("79", "silvercherrys") + `</urlset>`,
			}
			bodies[empty] = `<urlset/>`
			srv, _ := creatorSite(t, bodies)
			s := New()
			s.siteBase = srv.URL
			_, errs := collectCreators(context.Background(), t, s)
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") || !strings.Contains(errs[0].Error(), empty) {
				t.Errorf("errs = %v, want one naming the empty file", errs)
			}
		})
	}
	srv, _ := creatorSite(t, map[string]string{
		"/sitemap.xml":          clipsFirstIndex,
		"/sitemap_clips1.xml":   `<urlset>` + clipEntry("79", "35000001") + `</urlset>`,
		"/sitemap_clips2.xml":   `<urlset>` + clipEntry("79", "35000002") + `</urlset>`,
		"/sitemap_studios1.xml": `<urlset>` + studioEntry("79", "silvercherrys") + `</urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	if urls, errs := collectCreators(context.Background(), t, s); len(errs) != 0 || len(urls) != 1 {
		t.Errorf("clip files naming only known studios: got %v and %v", urls, errs)
	}
}
