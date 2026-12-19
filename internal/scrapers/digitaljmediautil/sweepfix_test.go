package digitaljmediautil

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
	srv := cumBuffetServer(func(w http.ResponseWriter, r *http.Request) {
		detailHits.Add(1)
		_, _ = fmt.Fprint(w, cumBuffetDetailHTML)
	})
	defer srv.Close()
	s := newCumBuffet(srv.URL)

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
	scenes, errs, _ := collect(t, newCumBuffet(srv.URL), srv.URL, scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want one parse error", len(scenes), errs)
	}
}

// Cards that stop parsing mid-walk are told apart from the end by the CDN
// asset paths, which do not depend on the card markup.
func TestUnparseableCardsMidWalkAreAParseError(t *testing.T) {
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/sample/"):
			_, _ = fmt.Fprint(w, cumBuffetDetailHTML)
		case r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, "<html>"+cumBuffetBlock+"</html>")
		default:
			pages.Add(1)
			_, _ = fmt.Fprint(w, `<html><div class="x"><img src="https://cdn.cumbuffet.com/preview/zz99/other.jpg"></div></html>`)
		}
	}))
	defer srv.Close()
	scenes, errs, _ := collect(t, newCumBuffet(srv.URL), srv.URL, scraper.ListOpts{})
	if len(scenes) != 1 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want one scene and one parse error", len(scenes), errs)
	}
}
