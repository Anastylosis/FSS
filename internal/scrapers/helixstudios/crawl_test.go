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
