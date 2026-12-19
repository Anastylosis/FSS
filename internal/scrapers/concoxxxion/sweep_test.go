package concoxxxion

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

type modeCase struct {
	name, studioURL, listing, detail, detailSuffix string
}

var allModes = []modeCase{
	{"clips", "https://hornyhousehold.com/", "listing_hh.html", "detail.html", "-streaming-scene-video.html"},
	{"conor channel", "https://www.conorcoxxx.com/conor-coxxx-clips.html", "listing_cc.html", "detail.html", "-streaming-scene-video.html"},
	{"movies", "https://www.conorcoxxx.com/watch-newest-concoxxxion-movies.html", "movies.html", "movie_detail.html", "-streaming-porn-videos.html"},
	{"performer", "https://www.conorcoxxx.com/648930/conor-coxxx-streaming-pornstar-videos.html", "performer.html", "detail.html", "-streaming-scene-video.html"},
}

// modeServer serves listing on page 1 and nothing after it; listing and detail
// bodies may be overridden. It counts detail requests.
func modeServer(t *testing.T, m modeCase, listing, detail []byte, details *atomic.Int32) *Scraper {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, m.detailSuffix) {
			details.Add(1)
			_, _ = w.Write(detail)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = w.Write(listing)
			return
		}
		_, _ = fmt.Fprint(w, `<html><body></body></html>`)
	}))
	t.Cleanup(srv.Close)
	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })
	s := New()
	s.Client = srv.Client()
	return s
}

func runOnce(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped int) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	return
}

func TestKnownScenesRoundTrip(t *testing.T) {
	for _, m := range allModes {
		t.Run(m.name, func(t *testing.T) {
			var details atomic.Int32
			s := modeServer(t, m, readFixture(t, m.listing), readFixture(t, m.detail), &details)
			first, errs, _ := runOnce(t, s, m.studioURL, scraper.ListOpts{})
			if len(first) == 0 || len(errs) != 0 {
				t.Fatalf("first run: %d scenes, %d errors %v", len(first), len(errs), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			details.Store(0)
			again, errs, stopped := runOnce(t, s, m.studioURL, scraper.ListOpts{KnownScenes: known})
			if len(again) != 0 || len(errs) != 0 || stopped != 1 {
				t.Errorf("second run: %d scenes, %d errors, %d StoppedEarly; want 0, 0, 1", len(again), len(errs), stopped)
			}
			if n := details.Load(); n != 0 {
				t.Errorf("%d detail requests on an all-known run", n)
			}
		})
	}
}

// A release date that will not parse is reported beside a loaded scene, which
// must not be marked detailMissing (and so refetched for 30 days).
func TestUnreadableReleaseDateDoesNotMarkScene(t *testing.T) {
	m := allModes[0]
	detail := strings.Replace(string(readFixture(t, m.detail)), "Oct 12, 2026", "Feb 31, 2026", 1)
	var details atomic.Int32
	s := modeServer(t, m, readFixture(t, m.listing), []byte(detail), &details)
	scenes, errs, _ := runOnce(t, s, m.studioURL, scraper.ListOpts{})
	if len(scenes) != 3 || len(errs) != 3 {
		t.Fatalf("got %d scenes, %d errors, want 3 and 3", len(scenes), len(errs))
	}
	for _, r := range scenes {
		if r.Scene.DetailMissing || r.Err != nil {
			t.Errorf("scene %s: detailMissing=%v err=%v, want complete", r.Scene.ID, r.Scene.DetailMissing, r.Err)
		}
	}
	for _, err := range errs {
		if scraper.Classify(err) != scraper.FailureParse {
			t.Errorf("error %v is not a parse error", err)
		}
	}
}

func TestKnownSceneUnreadableDateIsNotReported(t *testing.T) {
	m := allModes[0]
	detail := strings.Replace(string(readFixture(t, m.detail)), "Oct 12, 2026", "Feb 31, 2026", 1)
	var details atomic.Int32
	s := modeServer(t, m, readFixture(t, m.listing), []byte(detail), &details)
	items := parseListing(readFixture(t, m.listing), "x")
	known := map[scraper.SceneKey]bool{}
	for _, it := range items {
		known[scraper.SceneKey{SiteID: siteID, ID: it.id}] = true
	}
	scenes, errs, _ := runOnce(t, s, m.studioURL, scraper.ListOpts{KnownScenes: known})
	if len(scenes) != 0 || len(errs) != 0 {
		t.Errorf("%d scenes, %d errors, want none", len(scenes), len(errs))
	}
}

func TestEmptyFirstPage(t *testing.T) {
	empty := []byte(`<html><body></body></html>`)
	for _, m := range allModes {
		t.Run(m.name, func(t *testing.T) {
			var details atomic.Int32
			s := modeServer(t, m, empty, empty, &details)
			scenes, errs, _ := runOnce(t, s, m.studioURL, scraper.ListOpts{})
			want := 1
			if m.name == "performer" {
				want = 0
			}
			if len(scenes) != 0 || len(errs) != want {
				t.Fatalf("%d scenes, %d errors %v, want 0 and %d", len(scenes), len(errs), errs, want)
			}
			if want == 1 && scraper.Classify(errs[0]) != scraper.FailureParse {
				t.Errorf("error %v is not a parse error", errs[0])
			}
		})
	}
}
