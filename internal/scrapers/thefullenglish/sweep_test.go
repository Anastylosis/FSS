package thefullenglish

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

type tfeSite struct {
	mu    sync.Mutex
	paths []string
	times []time.Time
	// failPrefix makes every request whose path starts with it answer 500.
	failPrefix string
}

func (f *tfeSite) start(t *testing.T) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.paths = append(f.paths, r.URL.Path)
		f.times = append(f.times, time.Now())
		fail := f.failPrefix != "" && strings.HasPrefix(r.URL.Path, f.failPrefix)
		f.mu.Unlock()
		if fail {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		switch {
		case r.URL.Path == "/updates" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write(fixture(t, "listing_p1.html"))
		case r.URL.Path == "/updates":
			_, _ = w.Write(fixture(t, "listing_p2.html"))
		case r.URL.Path == "/models":
			_, _ = w.Write(fixture(t, "models.html"))
		case strings.HasPrefix(r.URL.Path, "/models/"):
			_, _ = w.Write(fixture(t, "model_page.html"))
		case strings.HasPrefix(r.URL.Path, "/updates/"):
			_, _ = w.Write(fixture(t, "detail.html"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = old })
}

func (f *tfeSite) hits(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, p := range f.paths {
		if strings.HasPrefix(p, prefix) && p != "/updates" {
			n++
		}
	}
	return n
}

func runAll(t *testing.T, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs, stopped int) {
	t.Helper()
	ch, _ := New().ListScenes(context.Background(), "https://www.thefullenglish.net/updates", opts)
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	return
}

func TestFailedModelListMarksScenes(t *testing.T) {
	site := &tfeSite{failPrefix: "/models"}
	site.start(t)
	scenes, _, _ := runAll(t, scraper.ListOpts{})
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	for _, r := range scenes {
		if !r.Scene.DetailMissing || r.Err == nil {
			t.Errorf("scene %s: detailMissing=%v err=%v, want marked with the cast error", r.Scene.ID, r.Scene.DetailMissing, r.Err)
		}
	}
}

func TestFailedModelPageMarksOnlySceneWithoutCast(t *testing.T) {
	site := &tfeSite{failPrefix: "/models/Aidan"}
	site.start(t)
	scenes, _, _ := runAll(t, scraper.ListOpts{})
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	for _, r := range scenes {
		wantMarked := len(r.Scene.Performers) == 0
		if r.Scene.DetailMissing != wantMarked {
			t.Errorf("scene %s: performers=%v detailMissing=%v", r.Scene.ID, r.Scene.Performers, r.Scene.DetailMissing)
		}
	}
}

func TestCastRequestsArePaced(t *testing.T) {
	site := &tfeSite{}
	site.start(t)
	const delay = 60 * time.Millisecond
	runAll(t, scraper.ListOpts{Delay: delay})
	site.mu.Lock()
	defer site.mu.Unlock()
	for i := 1; i < len(site.times); i++ {
		if gap := site.times[i].Sub(site.times[i-1]); gap < delay*3/4 {
			t.Errorf("request %d (%s) followed %s by %v, want at least %v", i, site.paths[i], site.paths[i-1], gap, delay)
		}
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	site := &tfeSite{}
	site.start(t)
	first, errs, _ := runAll(t, scraper.ListOpts{})
	if len(first) != 3 || errs != 0 {
		t.Fatalf("first run: %d scenes, %d errors", len(first), errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	site.mu.Lock()
	site.paths, site.times = nil, nil
	site.mu.Unlock()
	again, errs, stopped := runAll(t, scraper.ListOpts{KnownScenes: known})
	if len(again) != 0 || errs != 0 || stopped != 1 {
		t.Errorf("second run: %d scenes, %d errors, %d StoppedEarly; want 0, 0, 1", len(again), errs, stopped)
	}
	if n := site.hits("/updates/") + site.hits("/models"); n != 0 {
		t.Errorf("%d detail or cast requests on an all-known run", n)
	}
}
