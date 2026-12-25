package yourvids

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

// testdata/directory holds the live sitemap index and the creators file
// (fetched 2026-12-08), trimmed to 33 of its 2,360 entries. Replay fails any
// other request, so this also pins that the video sitemaps are not read.
func TestListCreatorsFromLiveSitemaps(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/directory")
	s := New()
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(urls) != 33 {
		t.Errorf("got %d creators, want 33", len(urls))
	}
	for _, u := range urls {
		if !strings.HasPrefix(u, "https://yourvids.com/creators/") || !s.MatchesURL(u) || s.PreferredStudioURL(u) != u {
			t.Errorf("%q is not in the form the scraper stores under", u)
		}
	}
	for _, want := range []string{
		"https://yourvids.com/creators/cattie",
		"https://yourvids.com/creators/rheasweet",
		"https://yourvids.com/creators/leina-sex",
		"https://yourvids.com/creators/sephypink",
	} {
		if !slices.Contains(urls, want) {
			t.Errorf("missing %s", want)
		}
	}
	rt.AssertAllUsed()
}

// creatorSite serves an index pointing at two creator files, a video file the
// directory must not read and a file on another host.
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

const twoFileIndex = `<?xml version="1.0" encoding="UTF-8"?>
<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  <sitemap><loc>{base}/sitemap-static.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap-creators.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap-creators-1.xml</loc></sitemap>
  <sitemap><loc>https://elsewhere.test/sitemap-creators.xml</loc></sitemap>
  <sitemap><loc>{base}/sitemap-videos.xml</loc></sitemap>
</sitemapindex>`

func TestListCreatorsDeduplicatesAndSkipsNonCreators(t *testing.T) {
	srv, hits := creatorSite(t, map[string]string{
		"/sitemap.xml": twoFileIndex,
		"/sitemap-creators.xml": `<urlset>
  <url><loc>{base}/creators/cattie</loc></url>
  <url><loc>{base}/creators/aerie/</loc></url>
  <url><loc>{base}/creators</loc></url>
  <url><loc>{base}/vids/some-video</loc></url>
  <url><loc>https://elsewhere.test/creators/intruder</loc></url>
</urlset>`,
		"/sitemap-creators-1.xml": `<urlset>
  <url><loc>{base}/creators/cattie</loc></url>
  <url><loc>{base}/creators/ladysilva</loc></url>
</urlset>`,
	})
	s := New()
	s.apiBase = srv.URL
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	want := []string{
		"https://yourvids.com/creators/cattie",
		"https://yourvids.com/creators/aerie",
		"https://yourvids.com/creators/ladysilva",
	}
	if !slices.Equal(urls, want) {
		t.Errorf("got %v, want %v", urls, want)
	}
	if got := hits(); !slices.Equal(got, []string{"/sitemap.xml", "/sitemap-creators.xml", "/sitemap-creators-1.xml"}) {
		t.Errorf("requests = %v, want the index and the two creator files only", got)
	}
}

func TestListCreatorsReportsAnIncompleteList(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemap.xml":          twoFileIndex,
		"/sitemap-creators.xml": `<urlset><url><loc>{base}/creators/cattie</loc></url></urlset>`,
	})
	s := New()
	s.apiBase = srv.URL
	urls, errs := collectCreators(t, s)
	if !slices.Equal(urls, []string{"https://yourvids.com/creators/cattie"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "sitemap-creators-1.xml") {
		t.Errorf("errs = %v, want one naming the missing file", errs)
	}
}

func TestListCreatorsNeverReportsZeroCreators(t *testing.T) {
	for name, bodies := range map[string]map[string]string{
		"no creators file": {
			"/sitemap.xml": `<sitemapindex><sitemap><loc>{base}/sitemap-static.xml</loc></sitemap></sitemapindex>`,
		},
		"empty creators file": {
			"/sitemap.xml":          `<sitemapindex><sitemap><loc>{base}/sitemap-creators.xml</loc></sitemap></sitemapindex>`,
			"/sitemap-creators.xml": `<urlset></urlset>`,
		},
		"index is an HTML page": {
			"/sitemap.xml": `<!DOCTYPE html><html><body>Maintenance</body></html>`,
		},
		"no index": {},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := creatorSite(t, bodies)
			s := New()
			s.apiBase = srv.URL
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
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatal("channel not closed after cancel")
		}
	}
}

func TestRootURLForms(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://yourvids.com", "https://yourvids.com/", "http://yourvids.com/",
		"https://www.yourvids.com", "https://www.yourvids.com/", "yourvids.com", "www.yourvids.com/",
		"https://YourVids.com/",
	} {
		if !s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = false", u)
		}
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true: the root must not be a studio", u)
		}
	}
	for _, u := range []string{
		"https://yourvids.com/creators/rheasweet", "https://yourvids.com/leina-sex",
		"https://yourvids.com/creators", "https://yourvids.com/vids", "https://yourvids.com/?page=2",
		"https://notyourvids.com/", "https://yourvids.com.evil.test/",
	} {
		if s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = true", u)
		}
	}
	if s.SuggestedDelay() != 2*time.Second {
		t.Errorf("SuggestedDelay = %v", s.SuggestedDelay())
	}
}

// A creator file that parses but lists nobody is a file the site lost, not a
// file of no creators: the list is incomplete.
func TestListCreatorsReportsAnEmptyCreatorFile(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemap.xml":            twoFileIndex,
		"/sitemap-creators.xml":   `<urlset><url><loc>{base}/creators/cattie</loc></url></urlset>`,
		"/sitemap-creators-1.xml": `<urlset/>`,
	})
	s := New()
	s.apiBase = srv.URL
	urls, errs := collectCreators(t, s)
	if !slices.Equal(urls, []string{"https://yourvids.com/creators/cattie"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "incomplete") || !strings.Contains(errs[0].Error(), "sitemap-creators-1.xml") {
		t.Errorf("errs = %v, want one naming the empty file", errs)
	}
}
