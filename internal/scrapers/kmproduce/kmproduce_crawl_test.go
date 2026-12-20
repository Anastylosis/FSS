package kmproduce

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func drain(ch <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

func TestKnownSceneCostsNoDetailRequest(t *testing.T) {
	var knownFetched atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/works-vr/":
			_, _ = fmt.Fprint(w, listingPageHTML([]string{"vrkm-1", "vrkm-2"}, 2, false))
		case "/works/vrkm-1":
			knownFetched.Store(true)
		case "/works/vrkm-2":
			_, _ = fmt.Fprint(w, detailPageHTML("vrkm-2", "Two", "", nil, "", nil, 1, "2026/1/1", 1))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/works-vr/", scraper.ListOpts{
		KnownIDs:    map[string]bool{"vrkm-1": true},
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "kmproduce", ID: "vrkm-1"}: true},
	})
	scenes, errs, stopped := drain(ch)
	if len(errs) != 0 || len(scenes) != 1 || scenes[0].Scene.ID != "vrkm-2" || !stopped {
		t.Errorf("scenes=%d errs=%v stopped=%v", len(scenes), errs, stopped)
	}
	if knownFetched.Load() {
		t.Error("detail requested for a known scene")
	}
}

func TestFailedDetailSendsOnlyTheError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/works-vr/":
			_, _ = fmt.Fprint(w, listingPageHTML([]string{"vrkm-1", "vrkm-2"}, 2, false))
		case "/works/vrkm-2":
			_, _ = fmt.Fprint(w, detailPageHTML("vrkm-2", "Two", "", nil, "", nil, 1, "2026/1/1", 1))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/works-vr/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(scenes) != 1 || scenes[0].Scene.ID != "vrkm-2" || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want only vrkm-2 and one error (the listing has no title for vrkm-1)", len(scenes), errs)
	}
}

func TestEmptyWorksSellIsQuiet(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/works-vr/":
			_, _ = fmt.Fprint(w, listingPageHTML([]string{"vrkm-1"}, 1, false))
		case "/works-sell/":
			_, _ = fmt.Fprint(w, listingPageHTML(nil, 0, false))
		default:
			_, _ = fmt.Fprint(w, detailPageHTML("vrkm-1", "One", "", nil, "", nil, 1, "2026/1/1", 1))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}

	ch, _ := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(scenes) != 1 || len(errs) != 0 {
		t.Fatalf("scenes=%d errs=%v, want 1 scene and no error", len(scenes), errs)
	}
}

func TestEmptyCatalogueIsAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html>redesign</html>")
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/works-vr/", scraper.ListOpts{})
	_, errs, _ := drain(ch)
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}

	// An actress page or tag may be empty.
	ch, _ = s.ListScenes(context.Background(), ts.URL+"/nanase_alice", scraper.ListOpts{})
	if _, errs, _ = drain(ch); len(errs) != 0 {
		t.Errorf("empty actress page: errs = %v", errs)
	}
}

func TestImpossibleDateIsReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/works-vr/":
			_, _ = fmt.Fprint(w, listingPageHTML([]string{"vrkm-1"}, 1, false))
		case "/works/vrkm-1":
			_, _ = fmt.Fprint(w, detailPageHTML("vrkm-1", "One", "", nil, "", nil, 1, "2026/13/45", 1))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/works-vr/", scraper.ListOpts{})
	scenes, errs, _ := drain(ch)
	if len(scenes) != 1 || !scenes[0].Scene.Date.IsZero() || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("scenes=%v errs=%v, want the scene undated plus one parse error", scenes, errs)
	}
}
