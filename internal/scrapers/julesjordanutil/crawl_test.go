package julesjordanutil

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

func collectAll(t *testing.T, ch <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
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
	return
}

func TestKnownSceneAskedBySiteIDFinishesPageWithoutDetailRequest(t *testing.T) {
	var mu sync.Mutex
	var detailPaths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/scenes/") {
			mu.Lock()
			detailPaths = append(detailPaths, r.URL.Path)
			mu.Unlock()
			_, _ = fmt.Fprint(w, detailTpl)
			return
		}
		if r.URL.Path == "/categories/movies_1_d.html" {
			_, _ = w.Write(buildListingPage("", []int{1, 2, 3, 4}))
			return
		}
		_, _ = fmt.Fprint(w, "<div>empty</div>")
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test-jj", ID: "scene-2"}: true},
		Delay:       time.Millisecond,
	})
	scenes, errs, stopped := collectAll(t, ch)
	if len(errs) != 0 || !stopped || len(scenes) != 3 {
		t.Fatalf("scenes=%d errs=%v stopped=%v, want 3 scenes, no errors, stopped", len(scenes), errs, stopped)
	}
	for _, p := range detailPaths {
		if strings.Contains(p, "scene-2_") {
			t.Errorf("detail requested for a known scene: %s", p)
		}
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "scene-2_vids"):
			http.Error(w, "gone", http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			_, _ = fmt.Fprint(w, detailTpl)
		case r.URL.Path == "/categories/movies_1_d.html":
			_, _ = w.Write(buildListingPage("", []int{1, 2}))
		default:
			_, _ = fmt.Fprint(w, "<div>empty</div>")
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{Delay: time.Millisecond})
	scenes, _, _ := collectAll(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (the failed one kept)", len(scenes))
	}
	for _, r := range scenes {
		if r.Scene.ID == "scene-2" {
			if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title != "Scene 2" {
				t.Errorf("scene-2 = %+v err=%v, want listing fields, DetailMissing and an error", r.Scene, r.Err)
			}
		}
	}
}

func TestEmptyFirstPageIsAParseErrorOnlyForTheWholeCatalogue(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<div>empty</div>")
	}))
	defer ts.Close()
	s := newTestScraper(ts)

	for _, tc := range []struct {
		url     string
		wantErr bool
	}{
		{ts.URL + "/categories/movies.html", true},
		{ts.URL + "/categories/other.html", false},
		{ts.URL + "/models/nobody.html", false},
	} {
		ch, _ := s.ListScenes(context.Background(), tc.url, scraper.ListOpts{Delay: time.Millisecond})
		_, errs, _ := collectAll(t, ch)
		if (len(errs) > 0) != tc.wantErr {
			t.Errorf("%s: errors = %v, want error=%v", tc.url, errs, tc.wantErr)
		}
	}
}

func TestDVDWalkAsksKnownBySiteIDAndKeepsFailedDetail(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/dvds/dvds.html":
			_, _ = fmt.Fprint(w, `<a href="/dvds/d.html" class="dvd-listing-card">
<div class="dvd-listing-bar"><span class="dvd-listing-name">D</span></div></a>`)
		case r.URL.Path == "/dvds/d.html":
			_, _ = fmt.Fprint(w, `<a href="/scenes/stored_vids.html">x</a><a href="/scenes/broken_vids.html">x</a><a href="/scenes/fine_vids.html">x</a>`)
		case strings.Contains(r.URL.Path, "broken_vids"):
			http.Error(w, "gone", http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			_, _ = fmt.Fprint(w, detailTpl)
		default:
			_, _ = fmt.Fprint(w, "<div>empty</div>")
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/dvds/dvds.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test-jj", ID: "stored"}: true},
		Delay:       time.Millisecond,
	})
	scenes, _, stopped := collectAll(t, ch)
	if !stopped || len(scenes) != 2 {
		t.Fatalf("scenes=%d stopped=%v, want 2 scenes (stored skipped, broken kept)", len(scenes), stopped)
	}
	for _, r := range scenes {
		if r.Scene.ID == "stored" {
			t.Error("known scene was fetched")
		}
		if r.Scene.ID == "broken" && (!r.Scene.DetailMissing || r.Err == nil || r.Scene.Series != "D") {
			t.Errorf("broken = %+v err=%v", r.Scene, r.Err)
		}
	}
}
