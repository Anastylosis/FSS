package empirestoreutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

const listingPath = "/shop-streaming-video-by-scene.html"

func runOnce(t *testing.T, ts *httptest.Server, url string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs int, stopped bool) {
	t.Helper()
	out := make(chan scraper.SceneResult)
	go crawlScraper(ts).Run(context.Background(), url, opts, out)
	return drain(out)
}

func TestKnownScenesRoundTrip(t *testing.T) {
	var detailHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == listingPath {
			for _, id := range []string{"100", "200"} {
				_, _ = fmt.Fprintf(w, itemTpl, id, id)
			}
			return
		}
		detailHits.Add(1)
		_, _ = fmt.Fprint(w, detailTpl)
	}))
	defer ts.Close()

	for name, url := range map[string]string{
		"default listing": ts.URL + "/",
		"explicit scenes": ts.URL + listingPath,
	} {
		t.Run(name, func(t *testing.T) {
			first, errs, _ := runOnce(t, ts, url, scraper.ListOpts{})
			if len(first) != 2 || errs != 0 {
				t.Fatalf("first run: %d scenes, %d errors", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			detailHits.Store(0)
			again, errs, stopped := runOnce(t, ts, url, scraper.ListOpts{KnownScenes: known})
			if len(again) != 0 || errs != 0 || !stopped || detailHits.Load() != 0 {
				t.Errorf("second run: scenes=%d errs=%d stopped=%v detail requests=%d", len(again), errs, stopped, detailHits.Load())
			}
		})
	}
}

// The site's own catalogue is never empty; a listing the operator names may be.
func TestEmptyListingIsAnErrorOnlyForTheWholeStore(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html>redesigned</html>")
	}))
	defer ts.Close()

	if scenes, errs, _ := runOnce(t, ts, ts.URL+"/", scraper.ListOpts{}); len(scenes) != 0 || errs != 1 {
		t.Errorf("whole store: scenes=%d errs=%d, want one parse error", len(scenes), errs)
	}
	if scenes, errs, _ := runOnce(t, ts, ts.URL+"/12345/studio/x.html", scraper.ListOpts{}); len(scenes) != 0 || errs != 0 {
		t.Errorf("studio listing: scenes=%d errs=%d, want a quiet end", len(scenes), errs)
	}
}

func TestUnparseableWidgetsMidWalkAreAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path != listingPath:
			_, _ = fmt.Fprint(w, detailTpl)
		case r.URL.Query().Get("page") == "":
			_, _ = fmt.Fprintf(w, itemTpl, "100", "100")
			_, _ = fmt.Fprint(w, `<ul class="pagination"><a href="?page=2">2</a><a href="?page=9">9</a></ul>`)
		default:
			_, _ = fmt.Fprint(w, `<div class="new-card" data-scene-id="777"></div><ul class="pagination"><a href="?page=2">2</a><a href="?page=9">9</a></ul>`)
		}
	}))
	defer ts.Close()
	scenes, errs, _ := runOnce(t, ts, ts.URL+listingPath, scraper.ListOpts{})
	if len(scenes) != 1 || errs != 1 {
		t.Errorf("scenes=%d errs=%d, want one scene and one parse error", len(scenes), errs)
	}
}

// A failed detail keeps the scene only when the listing gave a title.
func TestFailedDetailWithoutTitleSendsOnlyTheError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == listingPath {
			_, _ = fmt.Fprint(w, strings.Replace(fmt.Sprintf(itemTpl, "100", "100"), "<h6>Test Title</h6>", "<h6></h6>", 1))
			return
		}
		http.Error(w, "boom", http.StatusNotFound)
	}))
	defer ts.Close()
	scenes, errs, _ := runOnce(t, ts, ts.URL+listingPath, scraper.ListOpts{})
	if len(scenes) != 0 || errs != 1 {
		t.Errorf("scenes=%d errs=%d, want only the error", len(scenes), errs)
	}
}
