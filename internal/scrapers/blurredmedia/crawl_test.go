package blurredmedia

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

const twoVideos = `{"videos":{"current_page":1,"last_page":1,"total":2,"data":[
{"id":1,"title":"One","slug":"one","duration":"1:00","dateRelease":"Jun 19"},
{"id":2,"title":"Two","slug":"two","duration":"2:00","dateRelease":"Jun 18"}]}}`

func serve(detail http.HandlerFunc, hits *[]string) *httptest.Server {
	var mu sync.Mutex
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/videos" {
			_, _ = w.Write([]byte(twoVideos))
			return
		}
		mu.Lock()
		*hits = append(*hits, r.URL.Query().Get("slug"))
		mu.Unlock()
		detail(w, r)
	}))
}

func run(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) (scenes, errs, stopped int, got []scraper.SceneResult) {
	t.Helper()
	s := newFor("hotguysfuck")
	s.Client = ts.Client()
	s.apiBase = ts.URL
	ch, err := s.ListScenes(context.Background(), "https://www.hotguysfuck.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		got = append(got, r)
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	return
}

func TestFailedDetailKeepsOneMarkedScene(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusNotFound) }, &hits)
	defer ts.Close()
	scenes, errs, _, got := run(t, ts, scraper.ListOpts{})
	if scenes != 2 || errs != 0 {
		t.Fatalf("scenes=%d errs=%d, want 2 and 0", scenes, errs)
	}
	for _, r := range got {
		if r.Kind == scraper.KindScene && (!r.Scene.DetailMissing || r.Err == nil || r.Scene.Title == "") {
			t.Errorf("scene %s not marked: %+v", r.Scene.ID, r)
		}
	}
}

func TestKnownSceneNeedsNoDetailAndEmitsNoStub(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tags":[],"video":{"id":2,"title":"Two","slug":"two","dateRelease":"2026-06-18"}}`))
	}, &hits)
	defer ts.Close()
	scenes, _, stopped, got := run(t, ts, scraper.ListOpts{KnownIDs: map[string]bool{"1": true}})
	if scenes != 1 || stopped != 1 {
		t.Errorf("scenes=%d stopped=%d, want 1 and 1", scenes, stopped)
	}
	for _, r := range got {
		if r.Kind == scraper.KindScene && r.Scene.Title == "" {
			t.Errorf("blank stub scene emitted: %+v", r.Scene)
		}
	}
	if strings.Contains(strings.Join(hits, ","), "one") {
		t.Errorf("detail fetched for known scene: %v", hits)
	}
}

func TestUnparsableDetailDateIsReported(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"tags":[],"video":{"id":1,"title":"One","slug":"one","dateRelease":"soon"}}`))
	}, &hits)
	defer ts.Close()
	scenes, errs, _, _ := run(t, ts, scraper.ListOpts{})
	if scenes != 2 || errs != 2 {
		t.Errorf("scenes=%d errs=%d, want 2 scenes and one error each", scenes, errs)
	}
}
