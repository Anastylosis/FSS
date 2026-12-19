package timtales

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

func crawlServer(t *testing.T, hotDetail func(w http.ResponseWriter), hits *atomic.Int32) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/hot-scene":
			hits.Add(1)
			hotDetail(w)
		case "/videos/second-one":
			_, _ = fmt.Fprint(w, detailHTML("Second One Full", "July 2, 2024", "18:00", "Desc two."))
		default:
			_, _ = fmt.Fprint(w, listingHTML())
		}
	}))
	t.Cleanup(ts.Close)
	old := baseURL
	baseURL = ts.URL
	t.Cleanup(func() { baseURL = old })
	crawlClient = ts.Client()
}

var crawlClient *http.Client

func runAll(t *testing.T, opts scraper.ListOpts) (all []scraper.SceneResult) {
	t.Helper()
	s := &Scraper{client: crawlClient}
	ch, err := s.ListScenes(context.Background(), "", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		all = append(all, r)
	}
	return
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var hits atomic.Int32
	crawlServer(t, func(w http.ResponseWriter) { http.NotFound(w, nil) }, &hits)
	marked, scenes := 0, 0
	for _, r := range runAll(t, scraper.ListOpts{Workers: 1}) {
		if r.Kind == scraper.KindScene {
			scenes++
			if r.Err != nil {
				marked++
				if r.Scene.ID != "hot-scene" || r.Scene.Title == "" {
					t.Errorf("degraded scene lost listing fields: %+v", r.Scene)
				}
			}
		}
	}
	if scenes != 2 || marked != 1 {
		t.Errorf("scenes=%d marked=%d, want 2 and 1", scenes, marked)
	}
}

func TestBadDateIsReportedAndSceneKept(t *testing.T) {
	var hits atomic.Int32
	crawlServer(t, func(w http.ResponseWriter) {
		_, _ = fmt.Fprint(w, detailHTML("Hot", "Smarch 40, 2024", "24:13", "d"))
	}, &hits)
	scenes, errs := 0, 0
	for _, r := range runAll(t, scraper.ListOpts{Workers: 1}) {
		switch {
		case r.Kind == scraper.KindScene && r.Err == nil:
			scenes++
		case r.Kind == scraper.KindError:
			errs++
			if scraper.Classify(r.Err) != scraper.FailureParse {
				t.Errorf("want parse failure, got %v", r.Err)
			}
		}
	}
	if scenes != 2 || errs != 1 {
		t.Errorf("scenes=%d errs=%d, want 2 and 1", scenes, errs)
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits atomic.Int32
	crawlServer(t, func(w http.ResponseWriter) {
		_, _ = fmt.Fprint(w, detailHTML("Hot", "June 1, 2024", "1:00", "d"))
	}, &hits)
	opts := scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "hot-scene"}: true}}
	ids, stopped := []string{}, false
	for _, r := range runAll(t, opts) {
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
		stopped = stopped || r.Kind == scraper.KindStoppedEarly
	}
	if strings.Join(ids, ",") != "second-one" || !stopped || hits.Load() != 0 {
		t.Errorf("ids=%v stopped=%v detailHits=%d", ids, stopped, hits.Load())
	}
}

func TestRoundTripKnownScenesOnly(t *testing.T) {
	var hits atomic.Int32
	crawlServer(t, func(w http.ResponseWriter) {
		_, _ = fmt.Fprint(w, detailHTML("Hot", "June 1, 2024", "1:00", "d"))
	}, &hits)
	known := map[scraper.SceneKey]bool{}
	for _, r := range runAll(t, scraper.ListOpts{Workers: 1}) {
		if r.Kind == scraper.KindScene {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
	}
	if len(known) != 2 {
		t.Fatalf("first run emitted %d scenes", len(known))
	}
	hits.Store(0)
	scenes, errs, stopped := 0, 0, false
	for _, r := range runAll(t, scraper.ListOpts{Workers: 1, KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if scenes != 0 || errs != 0 || !stopped || hits.Load() != 0 {
		t.Errorf("second run: %d scenes, %d errors, stopped=%v, %d detail hits", scenes, errs, stopped, hits.Load())
	}
}

func TestBadDateErrorFollowsTheCompleteScene(t *testing.T) {
	var hits atomic.Int32
	crawlServer(t, func(w http.ResponseWriter) {
		_, _ = fmt.Fprint(w, detailHTML("Hot", "Smarch 40, 2024", "24:13", "d"))
	}, &hits)
	for _, r := range runAll(t, scraper.ListOpts{Workers: 1}) {
		if r.Kind == scraper.KindScene && (r.Err != nil || r.Scene.DetailMissing) {
			t.Errorf("scene with a bad date was marked: %+v", r.Scene.ID)
		}
	}
}
