package xxcelutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func card(slug string) string {
	return fmt.Sprintf(`<a href="/movies/%s"><video poster="//media.xx-cel.com/c/%s.jpg"></video></a>`, slug, slug)
}

type walkServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits []string
}

func (w *walkServer) paths() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.hits...)
}

// newWalkServer serves listing pages from pages (1-based; later pages are
// empty unless clamp) and a detail page for every slug not in failing.
func newWalkServer(t *testing.T, pages []string, clamp bool, failing map[string]bool) *walkServer {
	t.Helper()
	w := &walkServer{}
	w.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.hits = append(w.hits, r.URL.Path)
		w.mu.Unlock()
		var n int
		if _, err := fmt.Sscanf(r.URL.Path, "/movies/page-%d/", &n); err == nil {
			switch {
			case n >= 1 && n <= len(pages):
				_, _ = fmt.Fprint(rw, pages[n-1])
			case clamp:
				_, _ = fmt.Fprint(rw, pages[len(pages)-1])
			default:
				_, _ = fmt.Fprint(rw, `<div class="grid"></div>`)
			}
			return
		}
		if failing[strings.TrimPrefix(r.URL.Path, "/movies/")] {
			http.Error(rw, "boom", http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(rw, detailFixtureXC)
	}))
	t.Cleanup(w.Close)
	return w
}

func walk(t *testing.T, ts *walkServer, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	s := New(SiteConfig{SiteID: "xxcel", Domain: "xx-cel.com", Host: ts.URL, StudioName: "XX-Cel"})
	s.Client = ts.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, ts.URL, opts)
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

func ids(rs []scraper.SceneResult) map[string]bool {
	m := map[string]bool{}
	for _, r := range rs {
		m[r.Scene.ID] = true
	}
	return m
}

func TestKnownSceneFinishesPageAndSkipsDetail(t *testing.T) {
	ts := newWalkServer(t, []string{card("a") + card("b") + card("c"), card("d")}, false, nil)
	known := map[scraper.SceneKey]bool{{SiteID: "xxcel", ID: "b"}: true}
	scenes, errs, stopped := walk(t, ts, scraper.ListOpts{Workers: 1, KnownScenes: known})
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if got := ids(scenes); len(got) != 2 || !got["a"] || !got["c"] {
		t.Errorf("scenes = %v, want a and c (page finished, b skipped)", got)
	}
	if !stopped {
		t.Error("no StoppedEarly")
	}
	for _, p := range ts.paths() {
		if p == "/movies/b" || p == "/movies/page-2/" {
			t.Errorf("unexpected request %s", p)
		}
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	ts := newWalkServer(t, []string{card("a") + card("b")}, false, map[string]bool{"a": true})
	scenes, errs, _ := walk(t, ts, scraper.ListOpts{Workers: 1})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (the failed one kept)", len(scenes))
	}
	for _, r := range scenes {
		if r.Scene.ID == "a" {
			if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title != "A" || r.Scene.Thumbnail == "" {
				t.Errorf("scene a = %+v err=%v, want listing fields and DetailMissing", r.Scene, r.Err)
			}
		}
	}
	if len(errs) != 0 {
		t.Errorf("plain errors = %v, want none (the error rides on the scene)", errs)
	}
}

func TestClampedPastTheEndPagesDoNotLoop(t *testing.T) {
	ts := newWalkServer(t, []string{card("a") + card("b")}, true, nil)
	scenes, _, _ := walk(t, ts, scraper.ListOpts{Workers: 1})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	pages := 0
	for _, p := range ts.paths() {
		if strings.HasPrefix(p, "/movies/page-") {
			pages++
		}
	}
	if pages > 3 {
		t.Errorf("fetched %d listing pages, want the repeat guard to stop the walk early", pages)
	}
}

func TestListingFailureIsReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusNotFound)
	}))
	defer ts.Close()
	scenes, errs, _ := walk(t, &walkServer{Server: ts}, scraper.ListOpts{Workers: 1})
	if len(scenes) != 0 || len(errs) == 0 {
		t.Errorf("scenes=%d errs=%v, want an error and no scenes", len(scenes), errs)
	}
}

func TestRawCardsCountsDuplicatesNotPageLinks(t *testing.T) {
	body := []byte(card("a") + card("a") + card("b") + `<a href="/movies/page-2/">n</a>`)
	if got := rawCards(body); got != 3 {
		t.Errorf("rawCards = %d, want 3", got)
	}
}
