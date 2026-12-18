package puffyutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func collect(t *testing.T, s *Scraper, base string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), base, opts)
	if err != nil {
		t.Fatal(err)
	}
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
	return scenes, errs, stopped
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/":
			_, _ = fmt.Fprint(w, listingHTML(srv.URL))
		case "/videos/page-2/":
			_, _ = fmt.Fprint(w, "<html></html>")
		case "/videos/victoria-sucked/":
			_, _ = fmt.Fprint(w, detailA)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 2 || len(errs) != 0 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no separate error", len(scenes), errs)
	}
	for _, r := range scenes {
		failed := r.Scene.ID == "video-diana-gold"
		if (r.Err != nil) != failed || r.Scene.DetailMissing != failed {
			t.Errorf("scene %s: err=%v missing=%v", r.Scene.ID, r.Err, r.Scene.DetailMissing)
		}
		if failed && (r.Scene.Title != "Diana Gold" || r.Scene.Thumbnail == "") {
			t.Errorf("listing fields lost: %+v", r.Scene)
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var detailHits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos/":
			_, _ = fmt.Fprint(w, listingHTML(srv.URL))
		case "/videos/video-diana-gold":
			detailHits.Add(1)
			_, _ = fmt.Fprint(w, detailB)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "wetandpuffy", ID: "victoria-sucked"}: true}}
	scenes, _, stopped := collect(t, New(testConfig(srv.URL)), srv.URL, opts)
	if len(scenes) != 1 || scenes[0].Scene.ID != "video-diana-gold" {
		t.Fatalf("got %d scenes, want only video-diana-gold (page finished)", len(scenes))
	}
	if detailHits.Load() != 1 {
		t.Errorf("detail requests = %d, want 1", detailHits.Load())
	}
	if !stopped {
		t.Error("no StoppedEarly")
	}
}
