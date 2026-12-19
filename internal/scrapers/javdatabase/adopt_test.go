package javdatabase

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func collect(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

// A known card on page 1 must not stop the walk before the page's other
// cards, and its detail page is never requested.
func TestKnownCardFinishesPageWithoutDetailRequest(t *testing.T) {
	var mu sync.Mutex
	detail := map[string]int{}
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/movies/") {
			mu.Lock()
			detail[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write(censoredDetailHTML("Detail", "X", "2026-01-15", "10 min.", "S", "", "", nil, nil))
			return
		}
		_, _ = w.Write(listingHTML([]cardFixture{
			{url: ts.URL + "/movies/test-001/", label: "TEST-001", title: "One", date: "2026-01-15"},
			{url: ts.URL + "/movies/test-002/", label: "TEST-002", title: "Two", date: "2026-01-14"},
			{url: ts.URL + "/movies/test-003/", label: "TEST-003", title: "Three", date: "2026-01-13"},
		}, 0))
	}))
	defer ts.Close()

	known := map[scraper.SceneKey]bool{{SiteID: "javdatabase", ID: "TEST-001"}: true}
	res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{KnownScenes: known})

	ids := map[string]bool{}
	stopped := false
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			ids[r.Scene.ID] = true
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if !ids["TEST-002"] || !ids["TEST-003"] || ids["TEST-001"] || !stopped {
		t.Errorf("ids = %v stopped = %v, want 002 and 003 and StoppedEarly", ids, stopped)
	}
	if detail["/movies/test-001/"] != 0 {
		t.Error("detail page of a known scene was requested")
	}
}

// A failed detail page is reported and the scene is kept from its card.
func TestFailedDetailKeepsListingScene(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/movies/") {
			http.Error(w, "boom", http.StatusNotFound)
			return
		}
		_, _ = w.Write(listingHTML([]cardFixture{
			{url: ts.URL + "/movies/test-001/", label: "TEST-001", title: "One", date: "2026-01-15", studioName: "S", studioSlug: "s", thumb: "/t.webp"},
		}, 0))
	}))
	defer ts.Close()

	res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{})
	var scenes int
	for _, r := range res {
		if r.Kind != scraper.KindScene {
			continue
		}
		scenes++
		if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title != "One" || r.Scene.Thumbnail == "" {
			t.Errorf("scene = %+v err = %v, want marked listing scene with an error", r.Scene, r.Err)
		}
	}
	if scenes != 1 {
		t.Errorf("got %d scenes, want 1", scenes)
	}
}

// A page holding only filtered (sponsored) cards is not the end of the walk.
func TestWalkContinuesPastPageOfFilteredCards(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/movies/") {
			_, _ = w.Write(censoredDetailHTML("D", "X", "2026-01-15", "10 min.", "S", "", "", nil, nil))
			return
		}
		if strings.Contains(r.URL.Path, "/page/2/") {
			_, _ = w.Write(listingHTML([]cardFixture{{url: ts.URL + "/movies/test-009/", label: "TEST-009", title: "Nine", date: "2026-01-15"}}, 2))
			return
		}
		_, _ = w.Write(listingHTML([]cardFixture{{url: ts.URL + "/sponsor/x/", label: "AD", title: "Ad", date: "2026-01-15"}}, 2))
	}))
	defer ts.Close()

	res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{})
	for _, r := range res {
		if r.Kind == scraper.KindScene && r.Scene.ID == "TEST-009" {
			return
		}
	}
	t.Error("page 2 was never reached")
}

// A date that does not parse is reported, and the scene is kept.
func TestBadDateIsReported(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/movies/") {
			_, _ = w.Write(censoredDetailHTML("D", "X", "2026-13-45", "10 min.", "S", "", "", nil, nil))
			return
		}
		_, _ = w.Write(listingHTML([]cardFixture{{url: ts.URL + "/movies/test-001/", label: "TEST-001", title: "One", date: "2026-01-15"}}, 0))
	}))
	defer ts.Close()

	res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{})
	var scenes, errs int
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.Date.IsZero() {
				t.Error("card date was lost")
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 1 {
		t.Errorf("scenes = %d errors = %d, want 1 and 1", scenes, errs)
	}
}
