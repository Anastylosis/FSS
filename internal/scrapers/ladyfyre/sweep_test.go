package ladyfyre

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestUnreadableDateKeepsSceneComplete(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d"):
			_, _ = w.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(listingHTML, "https://www.ladyfyre.com", ""), "05/16/2026", "13/45/2026")))
		case strings.Contains(r.URL.Path, "/updates/"):
			_, _ = w.Write([]byte(detailHTML))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(ch)
	if len(scenes) != 2 || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	for _, r := range scenes {
		if r.Scene.DetailMissing {
			t.Errorf("%s marked detailMissing for a bad date", r.Scene.ID)
		}
	}
}

func TestFailedDetailWithoutTitleSendsOnlyError(t *testing.T) {
	ts := listingServer(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}
	// the listing's own titles are removed, so a failed detail has nothing to store
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "movies_1_d") {
			body := strings.ReplaceAll(listingHTML, "https://www.ladyfyre.com", "")
			body = titleRe.ReplaceAllString(body, "<h4></h4>")
			_, _ = w.Write([]byte(body))
			return
		}
		if strings.Contains(r.URL.Path, "/updates/") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte("<html></html>"))
	})
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(ch)
	if len(scenes) != 0 || len(errs) != 2 {
		t.Errorf("scenes=%d errs=%v, want 0 and 2", len(scenes), errs)
	}
}

func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	for _, path := range []string{"/tour/", "/tour/categories/movies.html", "/tour/models/LadyOliviaFyre.html"} {
		var details atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/models/"):
				_, _ = w.Write([]byte(modelPageHTML))
			case strings.Contains(r.URL.Path, "movies_1_d"):
				_, _ = w.Write([]byte(strings.ReplaceAll(listingHTML, "https://www.ladyfyre.com", "")))
			case strings.Contains(r.URL.Path, "/updates/"):
				details.Add(1)
				_, _ = w.Write([]byte(detailHTML))
			default:
				_, _ = w.Write([]byte("<html></html>"))
			}
		}))
		s := &Scraper{client: ts.Client(), baseOverride: ts.URL}
		ch, _ := s.ListScenes(context.Background(), ts.URL+path, scraper.ListOpts{})
		first, errs, _ := collect(ch)
		known := map[scraper.SceneKey]bool{}
		for _, r := range first {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
		if len(known) == 0 || len(errs) != 0 {
			t.Fatalf("%s: first run scenes=%d errs=%v", path, len(known), errs)
		}
		details.Store(0)
		ch, _ = s.ListScenes(context.Background(), ts.URL+path, scraper.ListOpts{KnownScenes: known})
		again, errs, stopped := collect(ch)
		if len(again) != 0 || !stopped || details.Load() != 0 || len(errs) != 0 {
			t.Errorf("%s: scenes=%d stopped=%v details=%d errs=%v", path, len(again), stopped, details.Load(), errs)
		}
		ts.Close()
	}
}
