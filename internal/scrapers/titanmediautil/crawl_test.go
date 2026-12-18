package titanmediautil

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
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/updates/page_1.html":
			_, _ = fmt.Fprint(w, listingHTML(srv.URL))
		case "/updates/page_2.html":
			_, _ = fmt.Fprint(w, "<html></html>")
		case "/trailers/Brand-Jun-19-2026.html":
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			http.Error(w, "boom", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	scenes, errs, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if len(errs) != 0 {
		t.Errorf("failed detail sent a separate error: %v", errs)
	}
	for _, r := range scenes {
		switch r.Scene.ID {
		case "1551":
			if r.Err != nil || r.Scene.DetailMissing || r.Scene.Duration == 0 {
				t.Errorf("good scene degraded: err=%v missing=%v", r.Err, r.Scene.DetailMissing)
			}
		case "1552":
			if r.Err == nil || !r.Scene.DetailMissing {
				t.Errorf("failed detail not reported: err=%v missing=%v", r.Err, r.Scene.DetailMissing)
			}
			if r.Scene.Title != "Jun. 12, 2026" || r.Scene.Thumbnail == "" {
				t.Errorf("listing fields lost: %+v", r.Scene)
			}
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var detailHits atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/updates/page_1.html":
			_, _ = fmt.Fprint(w, listingHTML(srv.URL))
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			detailHits.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "gloryholeswallow", ID: "1551"}: true}}
	scenes, _, stopped := collect(t, New(testConfig(srv.URL)), srv.URL, opts)
	if len(scenes) != 1 || scenes[0].Scene.ID != "1552" {
		t.Fatalf("got %d scenes, want only 1552 (page finished)", len(scenes))
	}
	if detailHits.Load() != 1 {
		t.Errorf("detail requests = %d, want 1 (none for the known scene)", detailHits.Load())
	}
	if !stopped {
		t.Error("no StoppedEarly")
	}
}

func TestSchemeLessPoster(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/updates/page_1.html":
			_, _ = fmt.Fprintf(w, `<div data-videoid="bVid7" data-videoposter="//cdn.example.com/p.jpg"><a href="%s/trailers/x.html" title="Jun. 1, 2026"></a></div>`, srv.URL)
		case "/updates/page_2.html":
			_, _ = fmt.Fprint(w, "<html></html>")
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer srv.Close()

	scenes, _, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 1 || scenes[0].Scene.Thumbnail != "https://cdn.example.com/p.jpg" {
		t.Fatalf("scenes = %+v", scenes)
	}
}

func TestDateWithTrailingNote(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/updates/page_1.html":
			_, _ = fmt.Fprintf(w, `<div data-videoid="bVid8" data-videoposter="/p.jpg"><a href="%s/trailers/x.html" title="Dec. 1, 2026 (Interview Only)"></a></div>`, srv.URL)
		case "/updates/page_2.html":
			_, _ = fmt.Fprint(w, "<html></html>")
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer srv.Close()

	scenes, _, _ := collect(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(scenes) != 1 || scenes[0].Scene.Date.Day() != 1 || scenes[0].Scene.Date.Month() != 12 {
		t.Fatalf("scenes = %+v", scenes)
	}
}
