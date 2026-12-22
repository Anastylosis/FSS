package mymemberutil

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestRunKnownCardCostsNoDetailRequest(t *testing.T) {
	var details atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == apiPath {
			listingHandler(makeTestVideos()).ServeHTTP(w, r)
			return
		}
		details.Add(1)
		_, _ = w.Write([]byte(detailHTML))
	}))
	defer ts.Close()

	s := New(testConfig())
	s.Client = ts.Client()
	s.SiteBase = ts.URL
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.Run(context.Background(), ts.URL, scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"200": true}}, out)
	}()
	var scenes []models.Scene
	for r := range out {
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r.Scene)
		}
	}
	if len(scenes) != 1 || scenes[0].ID != "100" {
		t.Fatalf("scenes = %v, want only 100", scenes)
	}
	if got := details.Load(); got != 1 {
		t.Errorf("detail requests = %d, want 1 (known card must cost none)", got)
	}
}

func TestRunFailedDetailSendsOneMarkedScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == apiPath {
			listingHandler(makeTestVideos()[:1]).ServeHTTP(w, r)
			return
		}
		http.Error(w, "boom", http.StatusNotFound)
	}))
	defer ts.Close()

	s := New(testConfig())
	s.Client = ts.Client()
	s.SiteBase = ts.URL
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.Run(context.Background(), ts.URL, scraper.ListOpts{Workers: 1}, out)
	}()
	var results []scraper.SceneResult
	for r := range out {
		if r.Kind == scraper.KindScene || r.Kind == scraper.KindError {
			results = append(results, r)
		}
	}
	if len(results) != 1 {
		t.Fatalf("got %d results, want exactly 1: %+v", len(results), results)
	}
	r := results[0]
	if r.Kind != scraper.KindScene {
		t.Fatalf("kind = %v, want KindScene", r.Kind)
	}
	if r.Err == nil {
		t.Error("scene result carries no error")
	}
	if !r.Scene.DetailMissing || r.Scene.ID != "100" {
		t.Errorf("scene = %+v, want ID 100 with DetailMissing", r.Scene)
	}
}

func listingHandler(videos []APIVideo) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		page := VideosPage{CurrentPage: 1, LastPage: 1, Total: len(videos), PerPage: 30, Data: videos}
		outer := apiResponse{OK: true}
		outer.Data, _ = json.Marshal(page)
		_ = json.NewEncoder(w).Encode(outer)
	})
}

func TestRunUnreadableDateIsReportedOnce(t *testing.T) {
	videos := makeTestVideos()[:2]
	videos[1].PublishDate = "garbled"
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == apiPath {
			listingHandler(videos).ServeHTTP(w, r)
			return
		}
		_, _ = w.Write([]byte(detailHTML))
	}))
	defer ts.Close()

	s := New(testConfig())
	s.Client = ts.Client()
	s.SiteBase = ts.URL
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.Run(context.Background(), ts.URL, scraper.ListOpts{Workers: 1}, out)
	}()
	scenes, errs := 0, 0
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing || r.Err != nil {
				t.Errorf("scene %s: DetailMissing=%v err=%v", r.Scene.ID, r.Scene.DetailMissing, r.Err)
			}
		case scraper.KindError:
			errs++
			if scraper.Classify(r.Err) != scraper.FailureParse {
				t.Errorf("not a parse failure: %v", r.Err)
			}
		}
	}
	if scenes != 2 || errs != 1 {
		t.Errorf("scenes=%d errs=%d, want 2/1", scenes, errs)
	}
}
