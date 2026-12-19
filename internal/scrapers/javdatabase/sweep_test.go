package javdatabase

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func countKinds(res []scraper.SceneResult) (scenes, errs, stopped int) {
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	return
}

func oneCardServer(t *testing.T, card func(base string) cardFixture, detailDate string) *httptest.Server {
	t.Helper()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/movies/") {
			_, _ = w.Write(censoredDetailHTML("D", "X", detailDate, "10 min.", "S", "", "", nil, nil))
			return
		}
		_, _ = w.Write(listingHTML([]cardFixture{card(ts.URL)}, 0))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestBadDateReportedOnceAndSceneComplete(t *testing.T) {
	ts := oneCardServer(t, func(b string) cardFixture {
		return cardFixture{url: b + "/movies/test-001/", label: "TEST-001", title: "One", date: "2026-13-45"}
	}, "2026-14-99")
	res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{})
	scenes, errs, _ := countKinds(res)
	if scenes != 1 || errs != 1 {
		t.Fatalf("scenes = %d errors = %d, want 1 and 1", scenes, errs)
	}
	for _, r := range res {
		if r.Kind == scraper.KindScene && r.Scene.DetailMissing {
			t.Error("scene with an unparseable date was marked detailMissing")
		}
	}
}

func TestNonDateReleaseTextIsNotAnError(t *testing.T) {
	for _, txt := range []string{"Unknown", "TBA", ""} {
		ts := oneCardServer(t, func(b string) cardFixture {
			return cardFixture{url: b + "/movies/test-001/", label: "TEST-001", title: "One", date: "2026-01-15"}
		}, txt)
		res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{})
		scenes, errs, _ := countKinds(res)
		if scenes != 1 || errs != 0 {
			t.Errorf("%q: scenes = %d errors = %d, want 1 and 0", txt, scenes, errs)
		}
		for _, r := range res {
			if r.Kind == scraper.KindScene && r.Scene.Date.IsZero() {
				t.Errorf("%q: card date lost", txt)
			}
		}
	}
}

func TestFailedDetailWithoutTitleStoresNothing(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/movies/") {
			http.Error(w, "boom", http.StatusNotFound)
			return
		}
		_, _ = w.Write(listingHTML([]cardFixture{{url: ts.URL + "/movies/test-001/", label: "TEST-001", title: "", date: "2026-01-15"}}, 0))
	}))
	defer ts.Close()
	res := collect(t, &Scraper{client: ts.Client()}, ts.URL+"/studios/s/", scraper.ListOpts{})
	scenes, errs, _ := countKinds(res)
	if scenes != 0 || errs != 1 {
		t.Errorf("scenes = %d errors = %d, want 0 and 1", scenes, errs)
	}
}

// Every URL mode walks the same listing, so one round trip covers them.
func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	for _, path := range []string{"/studios/s/", "/movies/", "/uncensored/", "/genres/g/", "/series/x/", "/idols/i/"} {
		var details atomic.Int32
		var ts *httptest.Server
		ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/movies/test-") {
				details.Add(1)
				_, _ = w.Write(censoredDetailHTML("D", "X", "2026-01-15", "10 min.", "S", "", "", nil, nil))
				return
			}
			_, _ = w.Write(listingHTML([]cardFixture{
				{url: ts.URL + "/movies/test-001/", label: "TEST-001", title: "One", date: "2026-01-15"},
				{url: ts.URL + "/movies/test-002/", label: "TEST-002", title: "Two", date: "2026-01-14"},
			}, 0))
		}))
		s := &Scraper{client: ts.Client()}
		first := collect(t, s, ts.URL+path, scraper.ListOpts{})
		known := map[scraper.SceneKey]bool{}
		for _, r := range first {
			if r.Kind == scraper.KindScene {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
		}
		if len(known) != 2 {
			t.Fatalf("%s: first run emitted %d scenes", path, len(known))
		}
		details.Store(0)
		scenes, _, stopped := countKinds(collect(t, s, ts.URL+path, scraper.ListOpts{KnownScenes: known}))
		if scenes != 0 || stopped != 1 || details.Load() != 0 {
			t.Errorf("%s: scenes = %d stopped = %d details = %d, want 0, 1, 0", path, scenes, stopped, details.Load())
		}
		ts.Close()
	}
}
