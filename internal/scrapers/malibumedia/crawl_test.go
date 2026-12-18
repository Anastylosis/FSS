package malibumedia

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func runResults(t *testing.T, s *Scraper, opts scraper.ListOpts) (res []scraper.SceneResult) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), s.base+"/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		res = append(res, r)
	}
	return
}

func TestColetteKnownFirstStillEmitsTheRest(t *testing.T) {
	ts := coletteServer(t, loadFixture(t, "colette_listing.html"), loadFixture(t, "colette_detail.html"))
	defer ts.Close()
	s := coletteScraper()
	s.base, s.Client = ts.URL, ts.Client()

	var ids []string
	stopped := false
	for _, r := range runResults(t, s, scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"orgy_is_the_new_black": true}}) {
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
		stopped = stopped || r.Kind == scraper.KindStoppedEarly
	}
	if strings.Join(ids, ",") != "skip_the_foreplay" || !stopped {
		t.Errorf("ids=%v stopped=%v, want the unknown scene and StoppedEarly", ids, stopped)
	}
}

func TestXArtFailedDetailKeptMarked(t *testing.T) {
	listing, detail := loadFixture(t, "xart_listing.html"), loadFixture(t, "xart_detail.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos/all/1":
			_, _ = w.Write(listing)
		case r.URL.Path == "/videos/first-time-lesbians":
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			_, _ = w.Write(detail)
		default:
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer ts.Close()
	s := xartScraper()
	s.base, s.Client = ts.URL, ts.Client()

	marked, plain := 0, 0
	for _, r := range runResults(t, s, scraper.ListOpts{Workers: 1}) {
		if r.Kind != scraper.KindScene {
			continue
		}
		if r.Err != nil {
			marked++
			if r.Scene.ID != "first-time-lesbians" || r.Scene.Title == "" {
				t.Errorf("degraded scene lost listing fields: %+v", r.Scene)
			}
		} else {
			plain++
		}
	}
	if marked != 1 || plain != 1 {
		t.Errorf("marked=%d plain=%d, want 1 and 1", marked, plain)
	}
}

func TestXArtKnownByKeyedLookupSkipsDetail(t *testing.T) {
	listing, detail := loadFixture(t, "xart_listing.html"), loadFixture(t, "xart_detail.html")
	var knownHits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos/all/1":
			_, _ = w.Write(listing)
		case r.URL.Path == "/videos/what-an-amazing-ass":
			knownHits.Add(1)
			_, _ = w.Write(detail)
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			_, _ = w.Write(detail)
		default:
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer ts.Close()
	s := xartScraper()
	s.base, s.Client = ts.URL, ts.Client()

	opts := scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "x-art", ID: "what-an-amazing-ass"}: true}}
	var ids []string
	stopped := false
	for _, r := range runResults(t, s, opts) {
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
		stopped = stopped || r.Kind == scraper.KindStoppedEarly
	}
	if knownHits.Load() != 0 || !stopped || len(ids) != 1 || ids[0] != "first-time-lesbians" {
		t.Errorf("ids=%v stopped=%v knownDetailHits=%d", ids, stopped, knownHits.Load())
	}
}
