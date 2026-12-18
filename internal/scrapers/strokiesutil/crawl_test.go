package strokiesutil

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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			_, _ = fmt.Fprint(w, listingHTML)
		case "/page2/":
			_, _ = fmt.Fprint(w, "<html></html>")
		case "/video/first-scene/":
			_, _ = fmt.Fprint(w, firstDetailHTML)
		case "/video/second-scene/":
			_, _ = fmt.Fprint(w, secondDetailHTML)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	defer srv.Close()

	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 3 || len(errs) != 0 {
		t.Fatalf("scenes=%d errs=%v, want 3 scenes and no separate error", len(scenes), errs)
	}
	for _, r := range scenes {
		failed := r.Scene.ID == "3771"
		if (r.Err != nil) != failed || r.Scene.DetailMissing != failed {
			t.Errorf("scene %s: err=%v missing=%v", r.Scene.ID, r.Err, r.Scene.DetailMissing)
		}
		if failed && (r.Scene.Thumbnail == "" || r.Scene.URL == "") {
			t.Errorf("listing fields lost: %+v", r.Scene)
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var detailHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			_, _ = fmt.Fprint(w, listingHTML)
		case strings.HasPrefix(r.URL.Path, "/video/"):
			detailHits.Add(1)
			_, _ = fmt.Fprint(w, secondDetailHTML)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "strokies", ID: "3769"}: true}}
	scenes, _, stopped := collect(t, New(testConfig(srv.URL)), srv.URL, opts)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (page finished)", len(scenes))
	}
	if detailHits.Load() != 2 {
		t.Errorf("detail requests = %d, want 2", detailHits.Load())
	}
	if !stopped {
		t.Error("no StoppedEarly")
	}
}
