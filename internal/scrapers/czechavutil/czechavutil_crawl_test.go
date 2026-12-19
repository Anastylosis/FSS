package czechavutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func collect(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

func testScraper(ts *httptest.Server, domain string) *Scraper {
	s := New(SiteConfig{SiteID: "test", Domain: domain, Studio: "Test"})
	s.Client = ts.Client()
	s.Base = ts.URL
	return s
}

func TestKnownScenesSkippedBeforeDetailRequest(t *testing.T) {
	var detailHits atomic.Int32
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			_, _ = fmt.Fprint(w, buildSitemap(ts.Listener.Addr().String(), []int{3, 2, 1}))
			return
		}
		if r.URL.Path == "/video/scene-2/" {
			detailHits.Add(1)
		}
		var id int
		_, _ = fmt.Sscanf(r.URL.Path, "/video/scene-%d/", &id)
		_, _ = fmt.Fprintf(w, detailTpl, id)
	}))
	defer ts.Close()

	scenes, errs, stopped := collect(t, testScraper(ts, ts.Listener.Addr().String()), ts.URL, scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test", ID: "scene-2"}: true},
	})
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 2 || !stopped {
		t.Fatalf("scenes=%d stopped=%v, want 2 and true", len(scenes), stopped)
	}
	if detailHits.Load() != 0 {
		t.Errorf("detail page of a stored scene was requested %d times", detailHits.Load())
	}
}

func TestFailedDetailKeepsSitemapScene(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sitemap.xml":
			_, _ = fmt.Fprint(w, buildSitemap(ts.Listener.Addr().String(), []int{2, 1}))
		case "/video/scene-2/":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprintf(w, detailTpl, 1)
		}
	}))
	defer ts.Close()

	scenes, errs, _ := collect(t, testScraper(ts, ts.Listener.Addr().String()), ts.URL, scraper.ListOpts{Workers: 1})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (one without detail)", len(scenes))
	}
	if len(errs) != 0 {
		t.Errorf("a scene-bearing result must not double as a bare error: %v", errs)
	}
	var kept bool
	for _, r := range scenes {
		if r.Scene.ID == "scene-2" {
			kept = r.Err != nil && r.Scene.Title == "Scene 2" && r.Scene.Duration == 600
		}
	}
	if !kept {
		t.Error("scene-2 was not kept with its sitemap fields and the detail error")
	}
}

func TestSitemapWithNoUsableEntryIsAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<?xml version="1.0"?><urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://elsewhere.test/x</loc></url></urlset>`)
	}))
	defer ts.Close()

	scenes, errs, _ := collect(t, testScraper(ts, "x.test"), ts.URL, scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want one error", len(scenes), errs)
	}
	if scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("want a parse error, got %v", errs[0])
	}
}

func TestFailedSitemapIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()

	scenes, errs, _ := collect(t, testScraper(ts, "x.test"), ts.URL, scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want one error", len(scenes), errs)
	}
}

func performerServer(t *testing.T, failing string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var detail atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/pages/search/":
			_, _ = fmt.Fprint(w, `<a href="/video/scene-1/">1</a><a href="/video/scene-2/">2</a>`)
		case "/video/" + failing + "/":
			detail.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			detail.Add(1)
			var id int
			_, _ = fmt.Sscanf(r.URL.Path, "/video/scene-%d/", &id)
			_, _ = fmt.Fprintf(w, searchDetailTpl, id, id, id)
		}
	}))
	t.Cleanup(ts.Close)
	return ts, &detail
}

const performerURL = "/pages/search/?q=Tereza&adult-performer"

func TestPerformerSearchFailedDetailIsAnErrorOnly(t *testing.T) {
	ts, _ := performerServer(t, "scene-2")
	scenes, errs, _ := collect(t, testScraper(ts, "x.test"), ts.URL+performerURL, scraper.ListOpts{Workers: 1})
	if len(scenes) != 1 || scenes[0].Scene.ID != "scene-1" {
		t.Fatalf("scenes = %+v, want only scene-1", scenes)
	}
	if len(errs) != 1 {
		t.Errorf("errors = %v, want one", errs)
	}
}

func TestKnownScenesRoundTripEveryMode(t *testing.T) {
	var sitemapTS *httptest.Server
	var sitemapDetail atomic.Int32
	sitemapTS = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			_, _ = fmt.Fprint(w, buildSitemap(sitemapTS.Listener.Addr().String(), []int{2, 1}))
			return
		}
		sitemapDetail.Add(1)
		_, _ = fmt.Fprintf(w, detailTpl, 1)
	}))
	defer sitemapTS.Close()
	perfTS, perfDetail := performerServer(t, "")

	modes := []struct {
		name   string
		ts     *httptest.Server
		url    string
		detail *atomic.Int32
	}{
		{"sitemap", sitemapTS, sitemapTS.URL, &sitemapDetail},
		{"performer", perfTS, perfTS.URL + performerURL, perfDetail},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			s := testScraper(m.ts, m.ts.Listener.Addr().String())
			first, _, _ := collect(t, s, m.url, scraper.ListOpts{})
			if len(first) != 2 {
				t.Fatalf("first run emitted %d scenes", len(first))
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			before := m.detail.Load()
			scenes, errs, stopped := collect(t, s, m.url, scraper.ListOpts{KnownScenes: known})
			if len(scenes) != 0 || len(errs) != 0 || !stopped || m.detail.Load() != before {
				t.Errorf("scenes=%d errs=%v stopped=%v detail requests=%d", len(scenes), errs, stopped, m.detail.Load()-before)
			}
		})
	}
}
