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
