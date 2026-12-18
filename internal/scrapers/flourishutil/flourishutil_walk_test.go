package flourishutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func walkServer(t *testing.T, pages map[string][]string, failDetail string, detailHits *[]string) *Scraper {
	t.Helper()
	var mu sync.Mutex
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/categories/movies_"):
			cards := pages[r.URL.Path]
			_, _ = fmt.Fprint(w, buildListingPage(cards, 1))
		case strings.Contains(r.URL.Path, "/trailers/"):
			mu.Lock()
			*detailHits = append(*detailHits, r.URL.Path)
			mu.Unlock()
			if failDetail != "" && strings.Contains(r.URL.Path, failDetail) {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, `<div class="description"><h3>d</h3><p>Desc.</p></div>`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	s := New(SiteConfig{SiteID: "testsite", Domain: "example.com", StudioName: "Test"})
	s.base = ts.URL
	return s
}

func collect(t *testing.T, s *Scraper, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), s.base+"/categories/movies_1_d.html", opts)
	if err != nil {
		t.Fatal(err)
	}
	var res []scraper.SceneResult
	for r := range ch {
		res = append(res, r)
	}
	return res
}

func card(id string) string {
	return parentCard(id, "S-"+id, "Scene "+id, "/t.jpg", "10:00", "2026-01-01", nil)
}

func TestShortPageDoesNotEndWalk(t *testing.T) {
	var hits []string
	s := walkServer(t, map[string][]string{
		"/categories/movies_1_d.html": {card("1"), card("2")},
		"/categories/movies_2_d.html": {card("3")},
	}, "", &hits)

	ids := map[string]bool{}
	for _, r := range collect(t, s, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			ids[r.Scene.ID] = true
		}
	}
	if len(ids) != 3 {
		t.Errorf("scene IDs = %v, want 1, 2 and 3", ids)
	}
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var hits []string
	s := walkServer(t, map[string][]string{
		"/categories/movies_1_d.html": {card("1")},
	}, "S-1", &hits)

	var scenes, errs int
	for _, r := range collect(t, s, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Err == nil || !r.Scene.DetailMissing || r.Scene.Title != "Scene 1" {
				t.Errorf("scene = %+v err = %v, want a marked listing scene with its error", r.Scene, r.Err)
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 0 {
		t.Errorf("scenes = %d, errors = %d, want 1 marked scene and no separate error", scenes, errs)
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits []string
	s := walkServer(t, map[string][]string{
		"/categories/movies_1_d.html": {card("1"), card("2"), card("3")},
	}, "", &hits)

	var ids []string
	var stopped bool
	for _, r := range collect(t, s, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "testsite", ID: "2"}: true},
	}) {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 2 || !stopped {
		t.Errorf("ids = %v stopped = %v, want the two unknown scenes and StoppedEarly", ids, stopped)
	}
	for _, h := range hits {
		if strings.Contains(h, "S-2") {
			t.Errorf("detail requested for a known scene: %v", hits)
		}
	}
}
