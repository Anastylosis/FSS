package helixstudios

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

const (
	firstPath  = "/1756413/helix-studios-moores-little-whore-streaming-scene-video.html"
	secondPath = "/1758059/helix-studios-archer-needs-moore-streaming-scene-video.html"
)

// front wraps the fixture server: failPath answers 404 and hits counts
// requests to watchPath.
func front(t *testing.T, failPath, watchPath string, hits *atomic.Int32) *httptest.Server {
	t.Helper()
	inner := newTestServer(t)
	t.Cleanup(inner.Close)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == watchPath {
			hits.Add(1)
		}
		if r.URL.Path == failPath {
			http.NotFound(w, r)
			return
		}
		inner.Config.Handler.ServeHTTP(w, r)
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var hits atomic.Int32
	ts := front(t, secondPath, "", &hits)
	s := newTestScraper(t, ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 1})
	marked, plain := 0, 0
	for r := range ch {
		if r.Kind != scraper.KindScene {
			continue
		}
		if r.Err != nil {
			marked++
			if r.Scene.ID != "1758059" || r.Scene.Title == "" {
				t.Errorf("degraded scene lost listing fields: %+v", r.Scene)
			}
		} else {
			plain++
		}
	}
	if marked != 1 || plain != 1 {
		t.Errorf("marked=%d plain=%d, want 1 and 1", marked, plain)
	}
}

func TestKnownByKeyedLookupSkipsDetail(t *testing.T) {
	var hits atomic.Int32
	ts := front(t, "", firstPath, &hits)
	s := newTestScraper(t, ts)
	opts := scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "helixstudios", ID: "1756413"}: true}}
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", opts)
	var ids []string
	stopped := false
	for r := range ch {
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
		stopped = stopped || r.Kind == scraper.KindStoppedEarly
	}
	if strings.Join(ids, ",") != "1758059" || !stopped || hits.Load() != 0 {
		t.Errorf("ids=%v stopped=%v detailHits=%d", ids, stopped, hits.Load())
	}
}

type runOut struct {
	scenes  []scraper.SceneResult
	errs    int
	kinds   []scraper.ResultKind
	stopped bool
}

func runKinds(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) runOut {
	t.Helper()
	ch, _ := s.ListScenes(context.Background(), url, opts)
	var o runOut
	for r := range ch {
		o.kinds = append(o.kinds, r.Kind)
		switch r.Kind {
		case scraper.KindScene:
			o.scenes = append(o.scenes, r)
		case scraper.KindError:
			o.errs++
		case scraper.KindStoppedEarly:
			o.stopped = true
		}
	}
	return o
}

func TestRoundTripKnownScenesOnly(t *testing.T) {
	for _, mode := range []string{"/", "/?series=62682"} {
		t.Run(mode, func(t *testing.T) {
			var hits atomic.Int32
			ts := front(t, "", firstPath, &hits)
			s := newTestScraper(t, ts)
			first := runKinds(t, s, ts.URL+mode, scraper.ListOpts{Workers: 1})
			if len(first.scenes) != 2 {
				t.Fatalf("first run: %d scenes", len(first.scenes))
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first.scenes {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			hits.Store(0)
			again := runKinds(t, s, ts.URL+mode, scraper.ListOpts{Workers: 1, KnownScenes: known})
			if len(again.scenes) != 0 || again.errs != 0 || !again.stopped || hits.Load() != 0 {
				t.Errorf("second run: %d scenes, %d errors, stopped=%v, detail hits=%d", len(again.scenes), again.errs, again.stopped, hits.Load())
			}
		})
	}
}

func TestStoppedEarlyComesOnceAfterPageScenes(t *testing.T) {
	var hits atomic.Int32
	ts := front(t, "", "", &hits)
	s := newTestScraper(t, ts)
	opts := scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "helixstudios", ID: "1756413"}: true}}
	o := runKinds(t, s, ts.URL+"/", opts)
	n := len(o.kinds)
	stops := 0
	for _, k := range o.kinds {
		if k == scraper.KindStoppedEarly {
			stops++
		}
	}
	if stops != 1 || o.kinds[n-1] != scraper.KindStoppedEarly {
		t.Errorf("kinds = %v, want one StoppedEarly last", o.kinds)
	}
}

func TestEmptyFirstPageParseErrorOnlyWithoutSeries(t *testing.T) {
	empty := readFixture(t, "empty.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(empty) }))
	defer ts.Close()
	s := newTestScraper(t, ts)
	if o := runKinds(t, s, ts.URL+"/", scraper.ListOpts{}); o.errs != 1 {
		t.Errorf("catalogue: %d errors, want 1", o.errs)
	}
	if o := runKinds(t, s, ts.URL+"/?series=62682", scraper.ListOpts{}); o.errs != 0 {
		t.Errorf("series: %d errors, want 0", o.errs)
	}
}
