package darkreachupdateitemutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// With only KnownScenes set, a rerun of each mode sends nothing and says it
// stopped early.
func TestKnownScenesAloneStopTheRerun(t *testing.T) {
	var requests atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/categories/updates_1_d.html", "/models/Sophie-Strauss.html":
			_, _ = fmt.Fprint(w, listingHTML)
		default:
			_, _ = fmt.Fprint(w, emptyHTML)
		}
	}))
	defer ts.Close()
	s := New(SiteConfig{
		ID: "spartavideo", SiteBase: ts.URL, Studio: "Sparta Video",
		MatchRe: regexp.MustCompile(`.*`),
	})
	drain := func(url string, opts scraper.ListOpts) (scenes []models.Scene, errs []error, stopped bool) {
		ch, _ := s.ListScenes(context.Background(), url, opts)
		for r := range ch {
			switch r.Kind {
			case scraper.KindScene:
				scenes = append(scenes, r.Scene)
			case scraper.KindError:
				errs = append(errs, r.Err)
			case scraper.KindStoppedEarly:
				stopped = true
			}
		}
		return
	}
	for _, url := range []string{ts.URL + "/studio/", ts.URL + "/models/Sophie-Strauss.html"} {
		first, errs, _ := drain(url, scraper.ListOpts{})
		if len(first) != 3 || len(errs) != 0 {
			t.Fatalf("%s first run: %d scenes, errors %v", url, len(first), errs)
		}
		known := map[scraper.SceneKey]bool{}
		for _, sc := range first {
			known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
		}
		scenes, errs, stopped := drain(url, scraper.ListOpts{KnownScenes: known})
		if len(scenes) != 0 || len(errs) != 0 || !stopped {
			t.Errorf("%s rerun: scenes %d, errors %v, stopped %v", url, len(scenes), errs, stopped)
		}
	}
}
