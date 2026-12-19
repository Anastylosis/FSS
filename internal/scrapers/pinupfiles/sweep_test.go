package pinupfiles

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

type counts struct{ listing, detail atomic.Int32 }

// echoServer answers every movies page with the same cards and a next link.
// After 40 listing requests it gives up so a looping walk fails the test
// instead of hanging it.
func echoServer(t *testing.T, c *counts, withNext bool) *httptest.Server {
	t.Helper()
	listing := loadFixture(t, "listing.html")
	detail := loadFixture(t, "detail.html")
	if withNext {
		listing += `<a class="next" href="/categories/movies/2/latest/">next</a>`
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/categories/movies/"):
			if c.listing.Add(1) > 40 {
				_, _ = fmt.Fprint(w, "<html></html>")
				return
			}
			_, _ = fmt.Fprint(w, listing)
		case strings.HasPrefix(r.URL.Path, "/models/"):
			_, _ = fmt.Fprint(w, listing)
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			c.detail.Add(1)
			_, _ = fmt.Fprint(w, detail)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestEchoedPageWithNextLinkEndsWalk(t *testing.T) {
	var c counts
	ts := echoServer(t, &c, true)
	s := New()
	s.base = ts.URL
	s.Client = ts.Client()
	n := 0
	for _, r := range collect(t, s, ts.URL+"/", scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			n++
		}
	}
	if n != 2 || c.listing.Load() > 3 {
		t.Errorf("scenes=%d listing requests=%d, want 2 scenes and the walk ended on page 2", n, c.listing.Load())
	}
}

func TestEmptyFirstPageOfCatalogueIsParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html><body></body></html>")
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.Client = ts.Client()

	var errs []error
	for _, r := range collect(t, s, ts.URL+"/", scraper.ListOpts{}) {
		if r.Kind == scraper.KindError {
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Fatalf("errors = %v, want one parse error", errs)
	}
	// A model page may be empty.
	for _, r := range collect(t, s, ts.URL+"/models/nobody.html", scraper.ListOpts{}) {
		if r.Kind == scraper.KindError {
			t.Errorf("model page: %v", r.Err)
		}
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	for _, mode := range []struct{ name, path string }{
		{"catalogue", "/"},
		{"model", "/models/stacey-poole.html"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			var c counts
			ts := echoServer(t, &c, false)
			s := New()
			s.base = ts.URL
			s.Client = ts.Client()

			first := collect(t, s, ts.URL+mode.path, scraper.ListOpts{})
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				if r.Kind == scraper.KindScene {
					known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
				}
				if r.Kind == scraper.KindError {
					t.Fatalf("first run error: %v", r.Err)
				}
			}
			if len(known) != 2 {
				t.Fatalf("first run: %d scenes, want 2", len(known))
			}
			c.detail.Store(0)
			c.listing.Store(0)
			scenes, stopped := 0, 0
			for _, r := range collect(t, s, ts.URL+mode.path, scraper.ListOpts{KnownScenes: known}) {
				switch r.Kind {
				case scraper.KindScene:
					scenes++
				case scraper.KindStoppedEarly:
					stopped++
				case scraper.KindError:
					t.Errorf("error: %v", r.Err)
				}
			}
			if scenes != 0 || stopped != 1 || c.detail.Load() != 0 {
				t.Errorf("second run: %d scenes, %d StoppedEarly, %d detail requests; want 0, 1, 0", scenes, stopped, c.detail.Load())
			}
		})
	}
}
