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

func xartCountingServer(t *testing.T, hits *atomic.Int32, failPath string, empty bool) *httptest.Server {
	t.Helper()
	listing, detail := loadFixture(t, "xart_listing.html"), loadFixture(t, "xart_detail.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos/all/1":
			if empty {
				_, _ = w.Write([]byte("<html><body></body></html>"))
				return
			}
			_, _ = w.Write(listing)
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			hits.Add(1)
			if r.URL.Path == failPath {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(detail)
		default:
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func knownFrom(res []scraper.SceneResult) map[scraper.SceneKey]bool {
	known := map[scraper.SceneKey]bool{}
	for _, r := range res {
		if r.Kind == scraper.KindScene {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
	}
	return known
}

func countKinds(res []scraper.SceneResult, k scraper.ResultKind) (n int) {
	for _, r := range res {
		if r.Kind == k {
			n++
		}
	}
	return
}

func TestRoundTripKnownScenesOnlyXArt(t *testing.T) {
	var hits atomic.Int32
	ts := xartCountingServer(t, &hits, "", false)
	s := xartScraper()
	s.base, s.Client = ts.URL, ts.Client()
	first := runResults(t, s, scraper.ListOpts{Workers: 1})
	if countKinds(first, scraper.KindScene) != 2 {
		t.Fatalf("first run: %d scenes", countKinds(first, scraper.KindScene))
	}
	hits.Store(0)
	again := runResults(t, s, scraper.ListOpts{Workers: 1, KnownScenes: knownFrom(first)})
	if countKinds(again, scraper.KindScene) != 0 || countKinds(again, scraper.KindError) != 0 ||
		countKinds(again, scraper.KindStoppedEarly) != 1 || hits.Load() != 0 {
		t.Errorf("second run: %d scenes, %d errors, %d stopped, %d detail hits",
			countKinds(again, scraper.KindScene), countKinds(again, scraper.KindError), countKinds(again, scraper.KindStoppedEarly), hits.Load())
	}
}

func TestRoundTripKnownScenesOnlyColette(t *testing.T) {
	var hits atomic.Int32
	listing, detail := loadFixture(t, "colette_listing.html"), loadFixture(t, "colette_detail.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/videos/") {
			hits.Add(1)
			_, _ = w.Write(detail)
			return
		}
		_, _ = w.Write(listing)
	}))
	defer ts.Close()
	s := coletteScraper()
	s.base, s.Client = ts.URL, ts.Client()
	first := runResults(t, s, scraper.ListOpts{Workers: 1})
	if countKinds(first, scraper.KindScene) != 2 {
		t.Fatalf("first run: %d scenes", countKinds(first, scraper.KindScene))
	}
	hits.Store(0)
	again := runResults(t, s, scraper.ListOpts{Workers: 1, KnownScenes: knownFrom(first)})
	if countKinds(again, scraper.KindScene) != 0 || countKinds(again, scraper.KindError) != 0 ||
		countKinds(again, scraper.KindStoppedEarly) != 1 || hits.Load() != 0 {
		t.Errorf("second run: %d scenes, %d errors, %d stopped, %d detail hits",
			countKinds(again, scraper.KindScene), countKinds(again, scraper.KindError), countKinds(again, scraper.KindStoppedEarly), hits.Load())
	}
}

func TestXArtStoppedEarlyLastAndOnce(t *testing.T) {
	var hits atomic.Int32
	ts := xartCountingServer(t, &hits, "", false)
	s := xartScraper()
	s.base, s.Client = ts.URL, ts.Client()
	opts := scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "x-art", ID: "what-an-amazing-ass"}: true}}
	res := runResults(t, s, opts)
	if countKinds(res, scraper.KindStoppedEarly) != 1 || res[len(res)-1].Kind != scraper.KindStoppedEarly {
		t.Errorf("want exactly one StoppedEarly, last; got %d results", len(res))
	}
}

func TestXArtEmptyFirstPageIsParseError(t *testing.T) {
	var hits atomic.Int32
	ts := xartCountingServer(t, &hits, "", true)
	s := xartScraper()
	s.base, s.Client = ts.URL, ts.Client()
	if n := countKinds(runResults(t, s, scraper.ListOpts{}), scraper.KindError); n != 1 {
		t.Errorf("%d errors, want 1", n)
	}
}

func TestColetteFailedDetailWithoutTitleStoresNothing(t *testing.T) {
	listing := loadFixture(t, "colette_listing.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/videos/") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(listing)
	}))
	defer ts.Close()
	s := coletteScraper()
	s.base, s.Client = ts.URL, ts.Client()
	res := runResults(t, s, scraper.ListOpts{Workers: 1})
	if n := countKinds(res, scraper.KindScene); n != 0 {
		t.Errorf("%d scenes stored, want none", n)
	}
	if n := countKinds(res, scraper.KindError); n != 2 {
		t.Errorf("%d errors, want 2", n)
	}
}
