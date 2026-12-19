package thelisaannvod

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestBadDateKeepsSceneComplete(t *testing.T) {
	ts := newTourServer(t, [][]string{{"1"}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/vod/scenes/") {
			_, _ = w.Write([]byte(`<title>T</title><div class="cell update_date"> 13/45/2025 </div>`))
			return
		}
		ts.Config.Handler.ServeHTTP(w, r)
	}))
	defer srv.Close()
	s := New()
	s.Client = srv.Client()
	s.baseOverride = srv.URL
	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(t, ch)
	if len(scenes) != 1 || len(errs) != 1 || scenes[0].DetailMissing {
		t.Errorf("scenes=%+v errs=%v, want one complete scene and one error", scenes, errs)
	}
}

func TestFailedDetailWithoutTitleSendsOnlyError(t *testing.T) {
	ts := newTourServer(t, [][]string{{"1"}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/vod/scenes/") {
			http.NotFound(w, r)
			return
		}
		rec := httptest.NewRecorder()
		ts.Config.Handler.ServeHTTP(rec, r)
		_, _ = w.Write([]byte(strings.ReplaceAll(rec.Body.String(), `data-title="Scene 1"`, `data-title=""`)))
	}))
	defer srv.Close()
	s := New()
	s.Client = srv.Client()
	s.baseOverride = srv.URL
	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(t, ch)
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want 0 and 1", len(scenes), errs)
	}
}

func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	for _, studio := range []string{"https://thelisaann.com/vod/", "https://thelisaann.com/vod/models/lisa-ann.html"} {
		ts := newTourServer(t, [][]string{{"1", "2", "3"}})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// the model listing is the same cards under its own stem
			r.URL.Path = strings.Replace(r.URL.Path, "/vod/models/lisa-ann_", "/vod/categories/movies_", 1)
			ts.Config.Handler.ServeHTTP(w, r)
		}))
		s := New()
		s.Client = srv.Client()
		s.baseOverride = srv.URL
		ch, _ := s.ListScenes(context.Background(), studio, scraper.ListOpts{})
		first, errs, _ := collect(t, ch)
		known := map[scraper.SceneKey]bool{}
		for _, sc := range first {
			known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
		}
		if len(known) != 3 || len(errs) != 0 {
			t.Fatalf("%s: first run %d scenes, errs %v", studio, len(known), errs)
		}
		ts.detailHits.Store(0)
		ch, _ = s.ListScenes(context.Background(), studio, scraper.ListOpts{KnownScenes: known})
		again, errs, stopped := collect(t, ch)
		if len(again) != 0 || !stopped || ts.detailHits.Load() != 0 || len(errs) != 0 {
			t.Errorf("%s: scenes=%d stopped=%v details=%d errs=%v", studio, len(again), stopped, ts.detailHits.Load(), errs)
		}
		srv.Close()
	}
}
