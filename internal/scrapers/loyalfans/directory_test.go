package loyalfans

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
		if r.Empty {
			t.Errorf("%s marked Empty: LoyalFans has no cheap signal for it", r.URL)
		}
		urls = append(urls, r.URL)
	}
	return urls, errs
}

// testdata/directory holds the live sitemap index (fetched 2026-12-08) cut to
// 8 of its 362 children, and model files 0, 10, 20 and 29 of the 30, each cut
// to its first 40 creators (three entries each) plus every creator whose slug
// holds a dot or a non-ASCII letter: 13 of the 21,014 in those four files.
// Replay fails any other request, so this also pins that the post, static and
// blog files are not read.
func TestListCreatorsFromLiveSitemaps(t *testing.T) {
	rt := httpx.ReplayFixtures(t, "testdata/directory")
	s := New()
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(urls) != 173 {
		t.Errorf("got %d creators, want 173", len(urls))
	}
	seen := map[string]bool{}
	for _, u := range urls {
		if seen[u] {
			t.Errorf("%s listed twice", u)
		}
		seen[u] = true
		if !strings.HasPrefix(u, "https://www.loyalfans.com/") || strings.HasSuffix(u, "/store") ||
			!s.MatchesURL(u) || s.MatchesRootURL(u) {
			t.Errorf("%q is not the profile form the scraper accepts", u)
		}
	}
	if urls[0] != "https://www.loyalfans.com/lfcreator1" || urls[len(urls)-1] != "https://www.loyalfans.com/emmer.sin" {
		t.Errorf("first/last = %q, %q", urls[0], urls[len(urls)-1])
	}
	for _, want := range []string{"https://www.loyalfans.com/carmenmaría", "https://www.loyalfans.com/elizabethdesireemusic.com"} {
		if !seen[want] {
			t.Errorf("%s not listed", want)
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

const (
	mf1 = "/sitemap/models/0.xml"
	mf2 = "/sitemap/models/1.xml"
)

const twoFileIndex = `<sitemapindex>
  <sitemap><loc>{base}/sitemap/xmls-static/static.xml</loc></sitemap>
  <sitemap><loc>{base}` + mf1 + `</loc></sitemap>
  <sitemap><loc>{base}/sitemap/posts/0.xml</loc></sitemap>
  <sitemap><loc>{base}` + mf2 + `</loc></sitemap>
  <sitemap><loc>https://elsewhere.test/sitemap/models/2.xml</loc></sitemap>
</sitemapindex>`

func model(base, slug string) string {
	return "<url><loc>" + base + "/" + slug + "</loc></url><url><loc>" + base + "/" + slug + "/store</loc></url>" +
		"<url><loc>" + base + "/" + slug + "/audio-store</loc></url>"
}

func TestListCreatorsKeepsOneProfileEntryPerCreator(t *testing.T) {
	srv, hits := creatorSite(t, map[string]string{
		"/sitemap/sitemap-index.xml": twoFileIndex,
		mf1: `<urlset>` + model("{base}", "bettie_bondage") + model("{base}", "big.booty_drika") + model("{base}", "robots.txt") +
			model("{base}", "api") + `<url><loc>https://elsewhere.test/intruder</loc></url></urlset>`,
		mf2: `<urlset>` + model("{base}", "big.booty_drika") + model("{base}", "carmenmaría") + `</urlset>`,
	})
	s := New()
	s.base = srv.URL
	urls, errs := collectCreators(t, s)
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	want := []string{
		"https://www.loyalfans.com/bettie_bondage",
		"https://www.loyalfans.com/big.booty_drika",
		"https://www.loyalfans.com/carmenmaría",
	}
	if !slices.Equal(urls, want) {
		t.Errorf("got %v, want %v", urls, want)
	}
	if got := hits(); !slices.Equal(got, []string{"/sitemap/sitemap-index.xml", mf1, mf2}) {
		t.Errorf("requests = %v, want the index and the two model files only", got)
	}
}

func TestListCreatorsReportsAnIncompleteList(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemap/sitemap-index.xml": twoFileIndex,
		mf1:                          `<urlset>` + model("{base}", "bettie_bondage") + `</urlset>`,
	})
	s := New()
	s.base = srv.URL
	urls, errs := collectCreators(t, s)
	if !slices.Equal(urls, []string{"https://www.loyalfans.com/bettie_bondage"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") || !strings.Contains(errs[0].Error(), "1.xml") {
		t.Errorf("errs = %v, want one naming the missing file", errs)
	}
}

func TestListCreatorsNeverReportsZeroCreators(t *testing.T) {
	for name, bodies := range map[string]map[string]string{
		"no models file": {
			"/sitemap/sitemap-index.xml": `<sitemapindex><sitemap><loc>{base}/sitemap/posts/0.xml</loc></sitemap></sitemapindex>`,
		},
		"empty models file": {
			"/sitemap/sitemap-index.xml": `<sitemapindex><sitemap><loc>{base}` + mf1 + `</loc></sitemap></sitemapindex>`,
			mf1:                          `<urlset></urlset>`,
		},
		"only refused slugs": {
			"/sitemap/sitemap-index.xml": `<sitemapindex><sitemap><loc>{base}` + mf1 + `</loc></sitemap></sitemapindex>`,
			mf1:                          `<urlset>` + model("{base}", "robots.txt") + `</urlset>`,
		},
		"index is an HTML page": {
			"/sitemap/sitemap-index.xml": `<!DOCTYPE html><html><body>Maintenance</body></html>`,
		},
		"no index": {},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := creatorSite(t, bodies)
			s := New()
			s.base = srv.URL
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
		"https://loyalfans.com", "https://loyalfans.com/", "http://loyalfans.com/",
		"https://www.loyalfans.com", "https://www.loyalfans.com/", "loyalfans.com", "www.loyalfans.com/",
		"https://LoyalFans.com/",
	} {
		if !s.MatchesRootURL(u) {
			t.Errorf("MatchesRootURL(%q) = false", u)
		}
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true: the root must not be a studio", u)
		}
	}
	for _, u := range []string{
		"https://www.loyalfans.com/bettie_bondage", "https://www.loyalfans.com/bettie_bondage/store",
		"https://www.loyalfans.com/?page=2", "https://notloyalfans.com/", "https://loyalfans.com.evil.test/",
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

// A model file that parses but lists no creator is a file the site lost: the
// list is incomplete.
func TestListCreatorsReportsAnEmptyModelFile(t *testing.T) {
	srv, _ := creatorSite(t, map[string]string{
		"/sitemap/sitemap-index.xml": twoFileIndex,
		mf1:                          `<urlset>` + model("{base}", "bettie_bondage") + `</urlset>`,
		mf2:                          `<urlset/>`,
	})
	s := New()
	s.base = srv.URL
	urls, errs := collectCreators(t, s)
	if !slices.Equal(urls, []string{"https://www.loyalfans.com/bettie_bondage"}) {
		t.Errorf("urls = %v", urls)
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "creator list incomplete") || !strings.Contains(errs[0].Error(), mf2) {
		t.Errorf("errs = %v, want one naming the empty file", errs)
	}
}
