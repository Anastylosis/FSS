package manyvids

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

// testdata/directory holds the live sitemap index (fetched 2026-12-08), cut to
// 9 of its 384 children, and profile files 1, 9, 18 and 27 of the 27, trimmed
// to 75 of their 5,000 profiles each. Replay fails any other request, so this
// also pins that the other child files are not read.
func TestListCreatorsFromLiveSitemaps(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/directory")
	s := New()
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(urls) != 300 {
		t.Errorf("got %d creators, want 300", len(urls))
	}
	seen := map[string]bool{}
	for _, u := range urls {
		if seen[u] {
			t.Errorf("%s listed twice", u)
		}
		seen[u] = true
		if !strings.HasPrefix(u, "https://www.manyvids.com/Profile/") || !s.MatchesURL(u) || s.MatchesRootURL(u) {
			t.Errorf("%q is not in the form the scraper stores under", u)
		}
		if _, err := creatorID(u); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	if urls[0] != "https://www.manyvids.com/Profile/18/velvet-skye/Store/Videos" ||
		urls[len(urls)-1] != "https://www.manyvids.com/Profile/1011805916/precumbubble/Store/Videos" {
		t.Errorf("first/last = %q, %q", urls[0], urls[len(urls)-1])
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

const (
	pf1 = "/sitemaps/profile/aaaa-bbbb/1.xml"
	pf2 = "/sitemaps/profile/aaaa-bbbb/2.xml"
)

const twoFileIndex = `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <sitemap><loc>{base}/sitemaps/static/core.xml</loc></sitemap>
  <sitemap><loc>{base}` + pf1 + `</loc></sitemap>
  <sitemap><loc>{base}` + pf2 + `</loc></sitemap>
  <sitemap><loc>https://elsewhere.test/sitemaps/profile/aaaa-bbbb/3.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemaps/video/cccc-dddd/1.xml</loc></sitemap>
</sitemapindex>`

func profile(base string, id, slug string) string {
	p := base + "/Profile/" + id + "/" + slug
	return "<url><loc>" + p + "/Store/Videos</loc></url><url><loc>" + p + "/Store/Items</loc></url>" +
		"<url><loc>" + p + "/Store/Custom</loc></url><url><loc>" + base + "/Activity/" + slug + "/" + id + "/club</loc></url>" +
		"<url><loc>" + p + "/live</loc></url>"
}

func TestListCreatorsDeduplicatesAndKeepsOnlyTheStoreEntry(t *testing.T) {
	srv, hits := creatorSite(t, map[string]string{
		"/sitemaps/sitemap.xml": twoFileIndex,
		pf1: `<urlset>` + profile("{base}", "18", "velvet-skye") + profile("{base}", "23", "bouncybritney") +
			`<url><loc>https://elsewhere.test/Profile/9/intruder/Store/Videos</loc></url></urlset>`,
		pf2: `<urlset>` + profile("{base}", "23", "bouncybritney") + profile("{base}", "26", "elle-caprice") + `</urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	want := []string{
		"https://www.manyvids.com/Profile/18/velvet-skye/Store/Videos",
		"https://www.manyvids.com/Profile/23/bouncybritney/Store/Videos",
		"https://www.manyvids.com/Profile/26/elle-caprice/Store/Videos",
	}
	if !slices.Equal(urls, want) {
		t.Errorf("got %v, want %v", urls, want)
	}
	if got := hits(); !slices.Equal(got, []string{"/sitemaps/sitemap.xml", pf1, pf2}) {
		t.Errorf("requests = %v, want the index and the two profile files only", got)
	}
}

func TestListCreatorsReportsAnIncompleteList(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemaps/sitemap.xml": twoFileIndex,
		pf1:                     `<urlset>` + profile("{base}", "18", "velvet-skye") + `</urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	urls, errs := collectCreators(t, s)
	if !slices.Equal(urls, []string{"https://www.manyvids.com/Profile/18/velvet-skye/Store/Videos"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") || !strings.Contains(errs[0].Error(), "2.xml") {
		t.Errorf("errs = %v, want one naming the missing file", errs)
	}
}

func TestListCreatorsNeverReportsZeroCreators(t *testing.T) {
	for name, bodies := range map[string]map[string]string{
		"no profile file": {
			"/sitemaps/sitemap.xml": `<sitemapindex><sitemap><loc>{base}/sitemaps/static/core.xml</loc></sitemap></sitemapindex>`,
		},
		"empty profile file": {
			"/sitemaps/sitemap.xml": `<sitemapindex><sitemap><loc>{base}` + pf1 + `</loc></sitemap></sitemapindex>`,
			pf1:                     `<urlset></urlset>`,
		},
		"index is an HTML page": {
			"/sitemaps/sitemap.xml": `<!DOCTYPE html><html><body>Maintenance</body></html>`,
		},
		"no index": {},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := creatorSite(t, bodies)
			s := New()
			s.siteBase = srv.URL
			urls, errs := collectCreators(t, s)
			if len(urls) != 0 || len(errs) != 1 {
				t.Errorf("got %v and %v, want exactly one error", urls, errs)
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
		"https://manyvids.com", "https://manyvids.com/", "http://manyvids.com/",
		"https://www.manyvids.com", "https://www.manyvids.com/", "manyvids.com", "www.manyvids.com/",
		"https://ManyVids.com/",
	} {
		if !s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = false", u)
		}
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true: the root must not be a studio", u)
		}
	}
	for _, u := range []string{
		"https://www.manyvids.com/Profile/18/velvet-skye/Store/Videos", "https://www.manyvids.com/Profile/18/velvet-skye",
		"https://www.manyvids.com/Store/Videos", "https://www.manyvids.com/?page=2",
		"https://notmanyvids.com/", "https://manyvids.com.evil.test/",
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
	urls, errs := collectCreators(t, s)
	if len(urls) != 0 || len(errs) != 1 {
		t.Errorf("got %v and %v, want exactly one error", urls, errs)
	}
}

// A profile file that parses but lists no creator is a file the site lost:
// the list is incomplete.
func TestListCreatorsReportsAnEmptyProfileFile(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemaps/sitemap.xml": twoFileIndex,
		pf1:                     `<urlset>` + profile("{base}", "18", "velvet-skye") + `</urlset>`,
		pf2:                     `<urlset></urlset>`,
	})
	s := New()
	s.siteBase = srv.URL
	urls, errs := collectCreators(t, s)
	if !slices.Equal(urls, []string{"https://www.manyvids.com/Profile/18/velvet-skye/Store/Videos"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") || !strings.Contains(errs[0].Error(), "2.xml") {
		t.Errorf("errs = %v, want one naming the empty file", errs)
	}
}
