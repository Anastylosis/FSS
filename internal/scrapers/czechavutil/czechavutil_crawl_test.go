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
