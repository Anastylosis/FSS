package nakednews

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestAnchorModeSendsAProgressTotal(t *testing.T) {
	ts := httptest.NewServer(testHandler(sampleItems(), sampleDetail()))
	defer ts.Close()
	total := 0
	for _, r := range run(t, ts.URL+"/naked-news-anchor-x-a104", scraper.ListOpts{}) {
		if r.Kind == scraper.KindTotal {
			total = r.Total
		}
	}
	if total != 2 {
		t.Errorf("progress total = %d, want 2", total)
	}
}

func TestFailedDetailWithoutTitleSendsOnlyError(t *testing.T) {
	h := testHandler([]listItem{{ProgramSegmentID: 5, Slug: "w5"}}, sampleDetail())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/rest/v1/program/programSegment/") {
			http.NotFound(w, r)
			return
		}
		h(w, r)
	}))
	defer ts.Close()
	scenes, errs := 0, 0
	for _, r := range run(t, ts.URL+"/archives", scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 0 || errs != 1 {
		t.Errorf("scenes=%d errs=%d, want 0 and 1", scenes, errs)
	}
}

func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	var details atomic.Int32
	h := testHandler(sampleItems(), sampleDetail())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/rest/v1/program/programSegment/") {
			details.Add(1)
		}
		h(w, r)
	}))
	defer ts.Close()
	for _, path := range []string{"/archives", "/archives?segmentid=3", "/naked-news-anchor-x-a104", "/2026/04", "/auditions", "/clip-store"} {
		first := run(t, ts.URL+path, scraper.ListOpts{})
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
		scenes, stopped := 0, false
		for _, r := range run(t, ts.URL+path, scraper.ListOpts{KnownScenes: known}) {
			switch r.Kind {
			case scraper.KindScene:
				scenes++
			case scraper.KindStoppedEarly:
				stopped = true
			case scraper.KindError:
				t.Errorf("%s: %v", path, r.Err)
			}
		}
		if scenes != 0 || !stopped || details.Load() != 0 {
			t.Errorf("%s: scenes=%d stopped=%v details=%d", path, scenes, stopped, details.Load())
		}
	}
}
