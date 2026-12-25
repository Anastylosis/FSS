package iwantclips

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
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

// testdata/directory holds the live artist sitemap (fetched 2026-12-08),
// trimmed to 250 of its 19,891 entries: every 80th, plus the one entry whose
// URL has no username. Replay fails any other request.
func TestListCreatorsFromLiveSitemap(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/directory")
	s := New()
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(urls) != 249 {
		t.Errorf("got %d creators, want 249 (250 entries, one without a username)", len(urls))
	}
	seen := map[string]bool{}
	for _, u := range urls {
		if seen[u] {
			t.Errorf("%s listed twice", u)
		}
		seen[u] = true
		if !strings.HasPrefix(u, "https://iwantclips.com/store/") || !s.MatchesURL(u) || s.MatchesRootURL(u) {
			t.Errorf("%q is not in the form the scraper stores under", u)
		}
		if _, _, err := storeParams(u); err != nil {
			t.Errorf("%q: %v", u, err)
		}
	}
	if urls[0] != "https://iwantclips.com/store/133/Goddess-Tierra" || urls[len(urls)-1] != "https://iwantclips.com/store/2077540/amnesyaa" {
		t.Errorf("first/last = %q, %q", urls[0], urls[len(urls)-1])
	}
	if seen["https://iwantclips.com/store/2012542/"] {
		t.Error("a store URL without a username was emitted")
	}
	rt.AssertAllUsed()
}

func sitemapSite(t *testing.T, body string) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != artistSitemapPath || body == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(body, "{base}", srv.URL)))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestListCreatorsDeduplicatesAndSkipsNonStores(t *testing.T) {
	srv := sitemapSite(t, `<urlset>
  <url><loc>{base}/store/133/Goddess-Tierra</loc></url>
  <url><loc>{base}/store/133/Goddess-Tierra</loc></url>
  <url><loc>{base}/store/133/Renamed</loc></url>
  <url><loc>{base}/store/192/Goddess-Jessica</loc></url>
  <url><loc>{base}/store/200/</loc></url>
  <url><loc>{base}/fetish/foot</loc></url>
  <url><loc>https://elsewhere.test/store/300/Intruder</loc></url>
</urlset>`)
	s := New()
	s.siteBase = srv.URL
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	want := []string{"https://iwantclips.com/store/133/Goddess-Tierra", "https://iwantclips.com/store/192/Goddess-Jessica"}
	if !slices.Equal(urls, want) {
		t.Errorf("got %v, want %v", urls, want)
	}
}

func TestListCreatorsReportsAnIncompleteList(t *testing.T) {
	s := New()
	s.siteBase = sitemapSite(t, "").URL
	urls, errs := collectCreators(t, s)
	if len(urls) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") {
		t.Errorf("got %v and %v, want exactly one incomplete-list error", urls, errs)
	}
}

func TestListCreatorsNeverReportsZeroCreators(t *testing.T) {
	for name, body := range map[string]string{
		"empty file":    `<urlset></urlset>`,
		"no stores":     `<urlset><url><loc>{base}/fetish/foot</loc></url></urlset>`,
		"HTML page":     `<!DOCTYPE html><html><body>Maintenance</body></html>`,
		"index instead": `<sitemapindex><sitemap><loc>{base}/sitemap/artist/sitemap_artist_1.xml</loc></sitemap></sitemapindex>`,
	} {
		t.Run(name, func(t *testing.T) {
			s := New()
			s.siteBase = sitemapSite(t, body).URL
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

func TestListCreatorsRecoversFromAPanic(t *testing.T) {
	s := New()
	s.client = nil
	urls, errs := collectCreators(t, s)
	if len(urls) != 0 || len(errs) != 1 {
		t.Errorf("got %v and %v, want exactly one error", urls, errs)
	}
}

func TestRootURLForms(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://iwantclips.com", "https://iwantclips.com/", "http://iwantclips.com/",
		"https://www.iwantclips.com", "https://www.iwantclips.com/", "iwantclips.com", "www.iwantclips.com/",
		"https://IWantClips.com/",
	} {
		if !s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = false", u)
		}
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true: the root must not be a studio", u)
		}
	}
	for _, u := range []string{
		"https://iwantclips.com/store/133/Goddess-Tierra", "https://iwantclips.com/home",
		"https://iwantclips.com/store", "https://iwantclips.com/?page=2",
		"https://notiwantclips.com/", "https://iwantclips.com.evil.test/",
	} {
		if s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = true", u)
		}
	}
	if s.SuggestedDelay() != 2*time.Second {
		t.Errorf("SuggestedDelay = %v", s.SuggestedDelay())
	}
}
