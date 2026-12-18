package swearlutil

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

func item(id string) string {
	return fmt.Sprintf(`{"id":%q,"title":"T %s","slug":"s-%s","videoSettings":{"duration":60}}`, id, id, id)
}

// walkServer serves list pages by number (pages declared as pagesField) and
// records the detail slugs requested; slugs in fail answer 500.
func walkServer(t *testing.T, pagesField int, lists map[string][]string, fail string, hits *[]string) *Scraper {
	t.Helper()
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/content/v1/videos" {
			items := lists[r.URL.Query().Get("page")]
			_, _ = fmt.Fprintf(w, `{"data":{"pages":%d,"items":[%s]}}`, pagesField, strings.Join(items, ","))
			return
		}
		slug := strings.TrimPrefix(r.URL.Path, "/api/content/v1/videos/")
		mu.Lock()
		*hits = append(*hits, slug)
		mu.Unlock()
		if slug == fail {
			http.Error(w, "boom", http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, detailJSON)
	}))
	t.Cleanup(srv.Close)
	s := New(testConfig())
	s.APIBase = srv.URL
	s.Client = srv.Client()
	return s
}

func run(t *testing.T, s *Scraper, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), "https://vrbangers.com", opts)
	if err != nil {
		t.Fatal(err)
	}
	var res []scraper.SceneResult
	for r := range ch {
		res = append(res, r)
	}
	return res
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var hits []string
	s := walkServer(t, 1, map[string][]string{"1": {item("1")}}, "s-1", &hits)

	var scenes, errs int
	for _, r := range run(t, s, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Err == nil || !r.Scene.DetailMissing || r.Scene.ID != "1" {
				t.Errorf("scene %+v err %v, want a marked scene carrying the error", r.Scene, r.Err)
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 0 {
		t.Errorf("scenes = %d, errors = %d", scenes, errs)
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits []string
	s := walkServer(t, 2, map[string][]string{"1": {item("1"), item("2"), item("3")}}, "", &hits)

	var ids []string
	var stopped bool
	for _, r := range run(t, s, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "vrbangers", ID: "2"}: true},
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
		if h == "s-2" {
			t.Errorf("detail requested for a known scene: %v", hits)
		}
	}
}

func TestMissingPageCountDoesNotEndWalk(t *testing.T) {
	var hits []string
	s := walkServer(t, 0, map[string][]string{"1": {item("1")}, "2": {item("2")}}, "", &hits)

	n := 0
	for _, r := range run(t, s, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			n++
		}
	}
	if n != 2 {
		t.Errorf("scenes = %d, want 2 (walk must continue to the empty page)", n)
	}
}

func TestEmptyFirstPageIsAnError(t *testing.T) {
	var hits []string
	s := walkServer(t, 0, nil, "", &hits)

	var errs int
	for _, r := range run(t, s, scraper.ListOpts{}) {
		if r.Kind == scraper.KindError {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}
