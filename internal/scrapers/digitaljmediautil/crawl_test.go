package digitaljmediautil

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

func cumBuffetServer(detail func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	two := strings.ReplaceAll(cumBuffetBlock, "0150zrt7", "0151abcd")
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/sample/"):
			detail(w, r)
		case r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, "<html>"+cumBuffetBlock+two+"</html>")
		default:
			_, _ = fmt.Fprint(w, "<html>empty</html>")
		}
	}))
}

func newCumBuffet(base string) *Scraper {
	cfg := cfgFor("cumbuffet")
	cfg.Base = base
	return New(cfg)
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	srv := cumBuffetServer(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "0151abcd") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, cumBuffetDetailHTML)
	})
	defer srv.Close()

	scenes, errs, _ := collect(t, newCumBuffet(srv.URL), srv.URL, scraper.ListOpts{})
	if len(scenes) != 2 || len(errs) != 0 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no separate error", len(scenes), errs)
	}
	for _, r := range scenes {
		failed := r.Scene.ID == "0151abcd"
		if (r.Err != nil) != failed || r.Scene.DetailMissing != failed {
			t.Errorf("scene %s: err=%v missing=%v", r.Scene.ID, r.Err, r.Scene.DetailMissing)
		}
		if failed && (r.Scene.Title == "" || r.Scene.Thumbnail == "") {
			t.Errorf("listing fields lost: %+v", r.Scene)
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var detailHits atomic.Int32
	srv := cumBuffetServer(func(w http.ResponseWriter, r *http.Request) {
		detailHits.Add(1)
		_, _ = fmt.Fprint(w, cumBuffetDetailHTML)
	})
	defer srv.Close()

	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "cumbuffet", ID: "0150zrt7"}: true}}
	scenes, _, stopped := collect(t, newCumBuffet(srv.URL), srv.URL, opts)
	if len(scenes) != 1 || scenes[0].Scene.ID != "0151abcd" {
		t.Fatalf("got %d scenes, want only 0151abcd (page finished)", len(scenes))
	}
	if detailHits.Load() != 1 {
		t.Errorf("detail requests = %d, want 1", detailHits.Load())
	}
	if !stopped {
		t.Error("no StoppedEarly")
	}
}
