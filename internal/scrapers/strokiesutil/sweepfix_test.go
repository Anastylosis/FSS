package strokiesutil

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownScenesRoundTrip(t *testing.T) {
	var detailHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			_, _ = fmt.Fprint(w, listingHTML)
		case strings.HasPrefix(r.URL.Path, "/video/"):
			detailHits.Add(1)
			_, _ = fmt.Fprint(w, secondDetailHTML)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))

	first, errs, _ := collect(t, s, srv.URL, scraper.ListOpts{})
	if len(first) != 3 || len(errs) != 0 {
		t.Fatalf("first run: %d scenes, errs %v", len(first), errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	detailHits.Store(0)
	again, errs, stopped := collect(t, s, srv.URL, scraper.ListOpts{KnownScenes: known})
	if len(again) != 0 || len(errs) != 0 || !stopped || detailHits.Load() != 0 {
		t.Errorf("second run: scenes=%d errs=%v stopped=%v detail requests=%d", len(again), errs, stopped, detailHits.Load())
	}
}

func TestChangedMarkupIsAParseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html>redesigned</html>")
	}))
	defer srv.Close()
	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want one parse error", len(scenes), errs)
	}
}

func TestUnparseableCardsMidWalkAreAParseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			_, _ = fmt.Fprint(w, listingHTML)
		case strings.HasPrefix(r.URL.Path, "/page"):
			_, _ = fmt.Fprint(w, `<div><span><img src="//cdn.strokies.com/tour/9001-someone/1.jpg"></span></div>`)
		default:
			_, _ = fmt.Fprint(w, secondDetailHTML)
		}
	}))
	defer srv.Close()
	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 3 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want three scenes and one parse error", len(scenes), errs)
	}
}

// The listing has no title, so a scene whose detail failed is only an error.
func TestFailedDetailWithoutTitleSendsOnlyTheError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			_, _ = fmt.Fprint(w, listingHTML)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/page") {
			_, _ = fmt.Fprint(w, "<html></html>")
			return
		}
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()
	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 3 {
		t.Errorf("scenes=%d errs=%d, want no scenes and three errors", len(scenes), len(errs))
	}
}
