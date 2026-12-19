package nookies

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A studio spanning several sites gets KnownScenes without KnownIDs; a rerun
// over stored scenes must send nothing, not blank stubs.
func TestKnownScenesAloneStopTheRerun(t *testing.T) {
	rec := &recorder{}
	ts := oldCMSServer(rec, "/videos", nil)
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/videos", scraper.ListOpts{Workers: 1})
	first, errs, _ := drain(ch)
	if len(first) == 0 || len(errs) != 0 {
		t.Fatalf("first run: %d scenes, errors %v", len(first), errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}

	rec = &recorder{}
	ts2 := oldCMSServer(rec, "/videos", nil)
	defer ts2.Close()
	s = &Scraper{client: ts2.Client(), base: ts2.URL}
	ch, _ = s.ListScenes(context.Background(), ts2.URL+"/videos", scraper.ListOpts{Workers: 1, KnownScenes: known})
	scenes, errs, stopped := drain(ch)
	if len(scenes) != 0 || len(errs) != 0 || !stopped {
		t.Errorf("rerun: scenes %+v, errors %v, stopped %v; want none and StoppedEarly", scenes, errs, stopped)
	}
	for _, p := range []string{"/video/3439/desiree-edens-milk-cookies", "/video/3438/mia-river-makes-him-rain-cum"} {
		if rec.has(p) {
			t.Errorf("rerun requested detail %s", p)
		}
	}
}

func TestKnownScenesAloneStopTheRerunInEveryOldCMSMode(t *testing.T) {
	for _, path := range []string{"/site/clubtug", "/tag/milf", "/model/x"} {
		t.Run(path, func(t *testing.T) {
			rec := &recorder{}
			ts := oldCMSServer(rec, path, nil)
			defer ts.Close()
			s := &Scraper{client: ts.Client(), base: ts.URL}
			ch, _ := s.ListScenes(context.Background(), ts.URL+path, scraper.ListOpts{Workers: 1})
			first, errs, _ := drain(ch)
			if len(first) != 2 || len(errs) != 0 {
				t.Fatalf("first run: %d scenes, errors %v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			rec = &recorder{}
			ts2 := oldCMSServer(rec, path, nil)
			defer ts2.Close()
			s = &Scraper{client: ts2.Client(), base: ts2.URL}
			ch, _ = s.ListScenes(context.Background(), ts2.URL+path, scraper.ListOpts{Workers: 1, KnownScenes: known})
			scenes, errs, stopped := drain(ch)
			if len(scenes) != 0 || len(errs) != 0 || !stopped {
				t.Errorf("rerun: scenes %d, errors %v, stopped %v", len(scenes), errs, stopped)
			}
			for _, h := range rec.hits {
				if strings.HasPrefix(h, "/video/") {
					t.Errorf("rerun requested detail %s", h)
				}
			}
		})
	}
}

func newCMSListServer(details *[]string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if id, ok := strings.CutPrefix(r.URL.Path, "/video/"); ok {
			*details = append(*details, id)
			_, _ = fmt.Fprintf(w, `<html><head><script type="application/ld+json">{"@type":"VideoObject","name":"Scene %s"}</script></head></html>`, id)
			return
		}
		if r.URL.Query().Get("page") == "1" && r.URL.Path != "/empty" {
			_, _ = fmt.Fprint(w, `<a href="/video/101">x</a><a href="/video/102">x</a>`)
			return
		}
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
}

func TestKnownScenesAloneStopTheRerunInEveryNewCMSMode(t *testing.T) {
	for _, path := range []string{"/videos", "/tag/milf"} {
		t.Run(path, func(t *testing.T) {
			var details []string
			ts := newCMSListServer(&details)
			defer ts.Close()
			s := New()
			s.client = ts.Client()
			out := make(chan scraper.SceneResult, 32)
			s.runNewCMS(context.Background(), ts.URL+path, "milfaf", scraper.ListOpts{Workers: 1}, out)
			close(out)
			first, errs, _ := drain(out)
			if len(first) != 2 || len(errs) != 0 {
				t.Fatalf("first run: %d scenes, errors %v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			details = nil
			out = make(chan scraper.SceneResult, 32)
			s.runNewCMS(context.Background(), ts.URL+path, "milfaf", scraper.ListOpts{Workers: 1, KnownScenes: known}, out)
			close(out)
			scenes, errs, stopped := drain(out)
			if len(scenes) != 0 || len(errs) != 0 || !stopped || len(details) != 0 {
				t.Errorf("rerun: scenes %d, errors %v, stopped %v, details %v", len(scenes), errs, stopped, details)
			}
		})
	}
}

// Only the real catalogue is a listing that is never empty: an unrecognised
// path falls back to /videos but may legitimately yield nothing.
func TestEmptyFirstPageErrorOnlyForTheCatalogue(t *testing.T) {
	run := func(path string, newCMS bool) []error {
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = fmt.Fprint(w, `<html></html>`)
		}))
		defer ts.Close()
		s := &Scraper{client: ts.Client(), base: ts.URL}
		var ch <-chan scraper.SceneResult
		if newCMS {
			out := make(chan scraper.SceneResult, 8)
			s.runNewCMS(context.Background(), ts.URL+path, "milfaf", scraper.ListOpts{}, out)
			close(out)
			ch = out
		} else {
			ch, _ = s.ListScenes(context.Background(), ts.URL+path, scraper.ListOpts{})
		}
		_, errs, _ := drain(ch)
		return errs
	}
	for _, newCMS := range []bool{false, true} {
		if errs := run("/videos", newCMS); len(errs) != 1 {
			t.Errorf("newCMS=%v /videos: errors %v, want one parse error", newCMS, errs)
		}
		if errs := run("/something-else", newCMS); len(errs) != 0 {
			t.Errorf("newCMS=%v unknown path: errors %v, want none", newCMS, errs)
		}
	}
}
