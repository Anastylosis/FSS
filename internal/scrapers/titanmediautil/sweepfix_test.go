package titanmediautil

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
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/updates/page_1.html":
			_, _ = fmt.Fprint(w, listingHTML(srv.URL))
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			detailHits.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))

	first, errs, _ := collect(t, s, srv.URL, scraper.ListOpts{})
	if len(first) != 2 || len(errs) != 0 {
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
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/updates/page_1.html":
			_, _ = fmt.Fprint(w, listingHTML(srv.URL))
		case strings.HasPrefix(r.URL.Path, "/updates/"):
			_, _ = fmt.Fprint(w, `<div class="item-video" data-videoid="bVid9">no poster here</div>`)
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer srv.Close()
	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 2 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want two scenes and one parse error", len(scenes), errs)
	}
}
