package venuslux

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

type fake struct {
	srv     *httptest.Server
	mu      sync.Mutex
	details []string
	pages   []string
}

func newFake(t *testing.T) *fake {
	t.Helper()
	f := &fake{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		write := func(s string) {
			_, _ = w.Write([]byte(strings.ReplaceAll(s, "https://venus-lux.com", f.srv.URL)))
		}
		f.mu.Lock()
		defer f.mu.Unlock()
		switch p := r.URL.Path; {
		case p == "/categories/movies_1_d.html":
			f.pages = append(f.pages, p)
			write(fixture(t, "listing1.html"))
		case p == "/categories/movies_2_d.html":
			f.pages = append(f.pages, p)
			write(fixture(t, "listing2.html"))
		case strings.HasPrefix(p, "/categories/"):
			f.pages = append(f.pages, p)
			write("<html></html>")
		case strings.HasPrefix(p, "/trailers/"):
			f.details = append(f.details, p)
			http.Error(w, "gone", http.StatusNotFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	old := siteBase
	siteBase = f.srv.URL
	t.Cleanup(func() { siteBase = old })
	return f
}

func collect(t *testing.T, f *fake, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	s := New()
	s.Client = f.srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://venus-lux.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

func TestKnownSceneFinishesPageThenStops(t *testing.T) {
	f := newFake(t)
	known := map[string]bool{"5730": true}
	got := collect(t, f, scraper.ListOpts{KnownIDs: known})
	scenes, stopped := 0, 0
	for _, r := range got {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	if scenes != 2 || stopped != 1 {
		t.Errorf("scenes=%d stopped=%d, want 2 and 1", scenes, stopped)
	}
	for _, d := range f.details {
		if strings.Contains(d, "Pt-2") {
			t.Errorf("detail fetched for known scene: %s", d)
		}
	}
	if len(f.pages) != 1 {
		t.Errorf("pages fetched = %v, want only page 1", f.pages)
	}
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	f := newFake(t)
	got := collect(t, f, scraper.ListOpts{})
	scenes := 0
	for _, r := range got {
		if r.Kind == scraper.KindScene {
			scenes++
			if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title == "" {
				t.Errorf("scene %s: missing=%v err=%v", r.Scene.ID, r.Scene.DetailMissing, r.Err)
			}
		}
		if r.Kind == scraper.KindError {
			t.Errorf("unexpected separate error: %v", r.Err)
		}
	}
	if scenes != 4 {
		t.Errorf("scenes = %d, want 4", scenes)
	}
}

// A listing that answers 404 past its end is a finished walk when the last
// page was short.
func TestNotFoundAfterShortPageEndsQuietly(t *testing.T) {
	f := newFake(t)
	old := f.srv.Config.Handler
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/categories/") && r.URL.Path > "/categories/movies_2_d.html" {
			http.NotFound(w, r)
			return
		}
		old.ServeHTTP(w, r)
	})
	got := collect(t, f, scraper.ListOpts{})
	scenes := 0
	for _, r := range got {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if scenes != 4 {
		t.Errorf("scenes = %d, want 4", scenes)
	}
}

func TestNotFoundAfterFullPageStaysAnError(t *testing.T) {
	f := newFake(t)
	old := f.srv.Config.Handler
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/categories/movies_2_d.html" {
			http.NotFound(w, r)
			return
		}
		// Rewritten: page 1 now links page 2, so its 404 is a failure and not
		// the end (see TestNotFoundOnPageTwoWithoutALinkIsTheEnd).
		if r.URL.Path == "/categories/movies_1_d.html" {
			_, _ = w.Write([]byte(strings.ReplaceAll(fixture(t, "listing1.html"), "https://venus-lux.com", f.srv.URL) +
				`<a href="/categories/movies_2_d.html">2</a>`))
			return
		}
		old.ServeHTTP(w, r)
	})
	errs := 0
	for _, r := range collect(t, f, scraper.ListOpts{}) {
		if r.Kind == scraper.KindError {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}

func TestRoundTripKnownScenesOnly(t *testing.T) {
	f := newFake(t)
	known := map[scraper.SceneKey]bool{}
	for _, r := range collect(t, f, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
	}
	f.details = nil
	scenes, errs, stopped := 0, 0, 0
	for _, r := range collect(t, f, scraper.ListOpts{KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	if scenes != 0 || errs != 0 || stopped != 1 || len(f.details) != 0 {
		t.Errorf("second run: %d scenes, %d errors, %d stopped, %d detail requests", scenes, errs, stopped, len(f.details))
	}
}

// A listing whose only page is short and links no page 2 is finished when
// page 2 answers 404.
func TestNotFoundOnPageTwoWithoutALinkIsTheEnd(t *testing.T) {
	f := newFake(t)
	old := f.srv.Config.Handler
	f.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/categories/movies_2_d.html" {
			http.NotFound(w, r)
			return
		}
		old.ServeHTTP(w, r)
	})
	scenes := 0
	for _, r := range collect(t, f, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if scenes == 0 {
		t.Error("no scenes from page 1")
	}
}
