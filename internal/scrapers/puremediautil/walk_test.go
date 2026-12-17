package puremediautil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type walkOut struct {
	scenes  []models.Scene
	errs    []error
	stopped bool
}

func drain(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) walkOut {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var w walkOut
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			w.scenes = append(w.scenes, r.Scene)
		case scraper.KindError:
			w.errs = append(w.errs, r.Err)
		case scraper.KindStoppedEarly:
			w.stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return w
}

func TestListScenes_knownSceneSkippedThenStoppedEarly(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	s := New(testConfig(ts.URL))
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "purets", ID: "19034"}: true}}
	w := drain(t, s, ts.URL, opts)
	if len(w.errs) != 0 {
		t.Fatalf("errors: %v", w.errs)
	}
	if len(w.scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (known one skipped)", len(w.scenes))
	}
	for _, sc := range w.scenes {
		if sc.ID == "19034" {
			t.Error("known scene was emitted")
		}
	}
	if !w.stopped {
		t.Error("no StoppedEarly after skipping a known scene")
	}
}

func TestListScenes_noKnownNoStoppedEarly(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	w := drain(t, New(testConfig(ts.URL)), ts.URL, scraper.ListOpts{})
	if w.stopped || len(w.scenes) != 3 {
		t.Errorf("stopped = %v, scenes = %d", w.stopped, len(w.scenes))
	}
}

func TestListScenes_emptyModelIndexIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<html><body>redesigned</body></html>`)
	}))
	defer srv.Close()
	w := drain(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(w.errs) != 1 || len(w.scenes) != 0 {
		t.Errorf("errs = %v, scenes = %d, want one error and no scenes", w.errs, len(w.scenes))
	}
}

func TestListScenes_modelPagesWithoutTrailersIsAnError(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tour/models/models.html" {
			_, _ = fmt.Fprint(w, modelsIndexHTML(srv.URL))
			return
		}
		_, _ = fmt.Fprint(w, `<html><body>no cards</body></html>`)
	}))
	defer srv.Close()
	w := drain(t, New(testConfig(srv.URL)), srv.URL, scraper.ListOpts{})
	if len(w.errs) != 1 || len(w.scenes) != 0 {
		t.Errorf("errs = %v, scenes = %d, want one error and no scenes", w.errs, len(w.scenes))
	}
}

func TestListScenes_cancelEndsWalkWithoutErrors(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := New(testConfig(ts.URL)).ListScenes(ctx, ts.URL, scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for r := range ch {
			if r.Kind == scraper.KindScene && r.Scene.ID == "" {
				t.Error("blank scene after cancel")
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("channel not closed after cancel")
	}
}
