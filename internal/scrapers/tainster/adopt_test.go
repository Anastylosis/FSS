package tainster

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func scrape(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	s := New()
	s.Client = ts.Client()
	s.baseURL = ts.URL
	ch, err := s.ListScenes(context.Background(), ts.URL+"/videos/all", opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

var lastPageLi = regexp.MustCompile(`(?m)^.*last-page.*$`)

// A known first card must not hide the second card of its page, and the known
// card's detail page is never requested.
func TestKnownFirstCardFinishesPage(t *testing.T) {
	var knownDetail atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/movie/12345/"):
			knownDetail.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		case strings.Contains(r.URL.Path, "/movie/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, listingHTML)
		}
	}))
	defer ts.Close()

	known := map[scraper.SceneKey]bool{{SiteID: "tainster", ID: "12345"}: true}
	ids := map[string]bool{}
	stopped := false
	for _, r := range scrape(t, ts, scraper.ListOpts{KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			ids[r.Scene.ID] = true
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || !ids["12346"] || !stopped {
		t.Errorf("ids = %v stopped = %v, want only 12346 and StoppedEarly", ids, stopped)
	}
	if knownDetail.Load() != 0 {
		t.Error("detail page of a known scene was fetched")
	}
}

// A listing that serves the same page for every page number ends on the
// repeat, and no scene is sent twice.
func TestRepeatedListingPageEndsWalk(t *testing.T) {
	var mu sync.Mutex
	listings := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			_, _ = fmt.Fprint(w, detailHTML)
			return
		}
		mu.Lock()
		listings++
		n := listings
		mu.Unlock()
		if n > 30 {
			_, _ = fmt.Fprint(w, "<html></html>")
			return
		}
		_, _ = fmt.Fprint(w, lastPageLi.ReplaceAllString(listingHTML, ""))
	}))
	defer ts.Close()

	seen := map[string]int{}
	for _, r := range scrape(t, ts, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			seen[r.Scene.ID]++
		}
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("scene %s sent %d times", id, n)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if listings > 3 {
		t.Errorf("made %d listing requests, want the walk to stop on the repeat", listings)
	}
}

// A detail failure is one marked scene carrying the error, not a second,
// unmarked scene next to a bare error.
func TestFailedDetailIsOneMarkedScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	for _, r := range scrape(t, ts, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindError:
			if strings.Contains(r.Err.Error(), "detail") {
				t.Errorf("standalone detail error: %v", r.Err)
			}
		case scraper.KindScene:
			if !r.Scene.DetailMissing || r.Err == nil {
				t.Errorf("scene %s not marked with its error", r.Scene.ID)
			}
		}
	}
}

// A date that does not parse is reported and the scene kept.
func TestBadDateIsReported(t *testing.T) {
	bad := strings.Replace(detailHTML, "15 May 2026", "31 Foo 2026", 1)
	if bad == detailHTML {
		t.Fatal("fixture has no date to replace")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			_, _ = fmt.Fprint(w, bad)
			return
		}
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	scenes, errs := 0, 0
	for _, r := range scrape(t, ts, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes == 0 || errs != scenes {
		t.Errorf("scenes = %d errors = %d, want one error per scene", scenes, errs)
	}
}
