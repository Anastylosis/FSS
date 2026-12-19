package blumedia

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func crawlRun(t *testing.T, opts scraper.ListOpts, failDetail string) (scenes []scraper.SceneResult, errs int, stopped bool, detailHits []string) {
	t.Helper()
	listing, detail := loadFixture(t, "bsb_listing.html"), loadFixture(t, "bsb_detail.html")
	var mu sync.Mutex
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/play/"):
			mu.Lock()
			detailHits = append(detailHits, r.URL.Path)
			mu.Unlock()
			if failDetail != "" && strings.Contains(r.URL.Path, failDetail) {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(detail)
		case r.URL.Path == "/episodes.php" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write(listing)
		default:
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer ts.Close()
	s := newFor("brokestraightboys")
	s.base = ts.URL
	s.Client = ts.Client()
	ch, err := s.ListScenes(context.Background(), ts.URL+"/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	scenes, _, _, _ := crawlRun(t, scraper.ListOpts{Workers: 1}, "Mzk2OA")
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	marked := 0
	for _, r := range scenes {
		if r.Err != nil {
			marked++
			if r.Scene.ID != "3968" || r.Scene.Title == "" || r.Scene.URL == "" {
				t.Errorf("degraded scene lost its listing fields: %+v", r.Scene)
			}
		}
	}
	if marked != 1 {
		t.Errorf("marked scenes = %d, want 1", marked)
	}
}

func TestKnownSceneSkippedMidPageAndBySiteID(t *testing.T) {
	// The first card is known: the others still come out, the
	// known one costs no detail request, and the walk reports StoppedEarly.
	opts := scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "brokestraightboys", ID: "3968"}: true},
	}
	scenes, _, stopped, hits := crawlRun(t, opts, "")
	if !stopped {
		t.Error("want StoppedEarly")
	}
	for _, r := range scenes {
		if r.Scene.ID == "3968" {
			t.Error("known scene emitted")
		}
	}
	if len(scenes) != 2 {
		t.Errorf("got %d scenes, want the 2 unknown ones", len(scenes))
	}
	for _, h := range hits {
		if strings.Contains(h, "Mzk2OA") {
			t.Errorf("detail fetched for a known scene: %s", h)
		}
	}
}

func TestRoundTripKnownScenesOnly(t *testing.T) {
	first, errs, _, _ := crawlRun(t, scraper.ListOpts{Workers: 1}, "")
	if len(first) != 3 || errs != 0 {
		t.Fatalf("first run: %d scenes, %d errors", len(first), errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	again, errs, stopped, hits := crawlRun(t, scraper.ListOpts{Workers: 1, KnownScenes: known}, "")
	if len(again) != 0 || errs != 0 || !stopped || len(hits) != 0 {
		t.Errorf("second run: %d scenes, %d errors, stopped=%v, %d detail hits", len(again), errs, stopped, len(hits))
	}
}

func TestStoppedEarlySentOnceAfterPageScenes(t *testing.T) {
	listing := loadFixture(t, "bsb_listing.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/episodes.php" && r.URL.Query().Get("page") == "1" {
			_, _ = w.Write(listing)
			return
		}
		_, _ = w.Write(loadFixture(t, "bsb_detail.html"))
	}))
	defer ts.Close()
	s := newFor("brokestraightboys")
	s.base, s.Client = ts.URL, ts.Client()
	opts := scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "brokestraightboys", ID: "3968"}: true}}
	ch, _ := s.ListScenes(context.Background(), ts.URL, opts)
	var kinds []scraper.ResultKind
	for r := range ch {
		kinds = append(kinds, r.Kind)
	}
	stops, last := 0, -1
	for i, k := range kinds {
		if k == scraper.KindStoppedEarly {
			stops++
			last = i
		}
	}
	if stops != 1 || last != len(kinds)-1 || len(kinds) != 4 {
		t.Errorf("kinds = %v, want total, 2 scenes then one StoppedEarly", kinds)
	}
}

func TestEmptyFirstPageIsParseError(t *testing.T) {
	scenes, errs, _, _ := crawlEmpty(t)
	if len(scenes) != 0 || errs != 1 {
		t.Errorf("scenes=%d errors=%d, want 0 and 1", len(scenes), errs)
	}
}

func crawlEmpty(t *testing.T) (scenes []scraper.SceneResult, errs int, stopped bool, hits []string) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body></body></html>"))
	}))
	defer ts.Close()
	s := newFor("brokestraightboys")
	s.base, s.Client = ts.URL, ts.Client()
	ch, _ := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{})
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs++
		}
	}
	return
}
