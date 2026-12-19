package elxplaylistutil

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A studio spanning several sites gets KnownScenes without KnownIDs; a rerun
// over stored scenes must send nothing and request no detail page.
func TestKnownScenesAloneStopTheRerun(t *testing.T) {
	var details []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/categories/movies_1_d.html":
			_, _ = w.Write([]byte(fixture(t, "lost1.html")))
		case strings.HasPrefix(p, "/categories/"):
			_, _ = w.Write([]byte("<html></html>"))
		default:
			mu.Lock()
			details = append(details, p)
			mu.Unlock()
			_, _ = w.Write([]byte(fixture(t, "lost_detail.html")))
		}
	}))
	defer srv.Close()
	s := New(lostCfg)
	s.base = srv.URL

	first := run(t, s, srv.URL+"/", scraper.ListOpts{})
	if len(first.scenes) == 0 || len(first.errs) != 0 {
		t.Fatalf("first run: %d scenes, errors %v", len(first.scenes), first.errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first.scenes {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}

	mu.Lock()
	details = nil
	mu.Unlock()
	w := run(t, s, srv.URL+"/", scraper.ListOpts{KnownScenes: known})
	if len(w.scenes) != 0 || len(w.errs) != 0 || !w.stopped || len(details) != 0 {
		t.Errorf("rerun: scenes %+v, errors %v, stopped %v, detail requests %v; want none and StoppedEarly", w.scenes, w.errs, w.stopped, details)
	}
}

func TestKnownScenesAloneStopTheCategoryRerun(t *testing.T) {
	var details []string
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch p := r.URL.Path; {
		case p == "/categories/blondes_1_d.html":
			_, _ = w.Write([]byte(fixture(t, "lost1.html")))
		case strings.HasPrefix(p, "/categories/"):
			_, _ = w.Write([]byte("<html></html>"))
		default:
			mu.Lock()
			details = append(details, p)
			mu.Unlock()
			_, _ = w.Write([]byte(fixture(t, "lost_detail.html")))
		}
	}))
	defer srv.Close()
	s := New(lostCfg)
	s.base = srv.URL
	url := srv.URL + "/categories/blondes.html"

	first := run(t, s, url, scraper.ListOpts{})
	if len(first.scenes) == 0 || len(first.errs) != 0 {
		t.Fatalf("first run: %d scenes, errors %v", len(first.scenes), first.errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first.scenes {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	mu.Lock()
	details = nil
	mu.Unlock()
	w := run(t, s, url, scraper.ListOpts{KnownScenes: known})
	if len(w.scenes) != 0 || len(w.errs) != 0 || !w.stopped || len(details) != 0 {
		t.Errorf("rerun: scenes %d, errors %v, stopped %v, detail requests %v", len(w.scenes), w.errs, w.stopped, details)
	}
}

// A CMS that clamps past the end onto a page of unparseable cards carries no
// IDs for the repeat guard; the walk still has to end.
func TestClampedUnparsablePagesEnd(t *testing.T) {
	var hits int
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		hits++
		mu.Unlock()
		_, _ = w.Write([]byte(`<div class="mpp-playlist-item" data-link="/updates/x.html">`))
	}))
	defer srv.Close()
	s := New(lostCfg)
	s.base = srv.URL
	w := run(t, s, srv.URL+"/", scraper.ListOpts{})
	if len(w.errs) != 1 || hits != maxFilteredPages {
		t.Errorf("errors %v, %d requests; want one parse error after %d", w.errs, hits, maxFilteredPages)
	}
}
