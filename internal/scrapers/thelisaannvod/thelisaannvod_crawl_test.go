package thelisaannvod

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownFirstCardKeepsTheRestOfThePage(t *testing.T) {
	ts := newTourServer(t, [][]string{{"1", "2", "3"}})
	s := newTestScraper(ts)

	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{
		Workers:     1,
		KnownIDs:    map[string]bool{"1": true},
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "1"}: true},
	})
	scenes, errs, stopped := collect(t, ch)
	if len(errs) != 0 || len(scenes) != 2 || !stopped {
		t.Errorf("scenes=%d errs=%v stopped=%v, want scenes 2 and 3", len(scenes), errs, stopped)
	}
	if got := ts.detailHits.Load(); got != 2 {
		t.Errorf("detail fetches = %d, want 2", got)
	}
}

func TestFailedDetailKeepsTheScene(t *testing.T) {
	ts := newTourServer(t, [][]string{{"1", "2"}})
	// Same listing, details 404.
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/vod/scenes/scene2") {
			http.NotFound(w, r)
			return
		}
		ts.Config.Handler.ServeHTTP(w, r)
	}))
	defer broken.Close()
	s := New()
	s.Client = broken.Client()
	s.baseOverride = broken.URL

	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{Workers: 1})
	var got []scraper.SceneResult
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			got = append(got, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 0 || len(got) != 2 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no separate error", len(got), errs)
	}
	for _, r := range got {
		failed := r.Scene.ID == "2"
		if r.Scene.DetailMissing != failed || (r.Err != nil) != failed {
			t.Errorf("%s: DetailMissing=%v err=%v", r.Scene.ID, r.Scene.DetailMissing, r.Err)
		}
		if failed && (r.Scene.Title != "Scene 2" || len(r.Scene.PriceHistory) != 1) {
			t.Errorf("failed scene lost its listing fields: %+v", r.Scene)
		}
	}
}

func TestEmptyCatalogueIsAParseErrorButAModelMayBeEmpty(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html>redesign</html>")
	}))
	defer srv.Close()
	s := New()
	s.Client = srv.Client()
	s.baseOverride = srv.URL

	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{})
	_, errs, _ := collect(t, ch)
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("catalogue: errs = %v, want one parse error", errs)
	}

	ch, _ = s.ListScenes(context.Background(), "https://thelisaann.com/vod/models/nobody.html", scraper.ListOpts{})
	if _, errs, _ = collect(t, ch); len(errs) != 0 {
		t.Errorf("model: errs = %v, want none", errs)
	}
}

func TestListingFailureAfterPageOneKeepsEarlierScenes(t *testing.T) {
	ts := newTourServer(t, [][]string{{"1", "2"}})
	flaky := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "movies_2_d") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		ts.Config.Handler.ServeHTTP(w, r)
	}))
	defer flaky.Close()
	s := New()
	s.Client = flaky.Client()
	s.baseOverride = flaky.URL

	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(t, ch)
	if len(scenes) != 2 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want the two scenes and the page-2 error", len(scenes), errs)
	}
}

func TestUnreadableDetailDateIsReported(t *testing.T) {
	ts := newTourServer(t, [][]string{{"1"}})
	odd := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/vod/scenes/") {
			_, _ = fmt.Fprint(w, `<title>T</title><div class="cell update_date"> 13/45/2025 </div>`)
			return
		}
		ts.Config.Handler.ServeHTTP(w, r)
	}))
	defer odd.Close()
	s := New()
	s.Client = odd.Client()
	s.baseOverride = odd.URL

	ch, _ := s.ListScenes(context.Background(), "https://thelisaann.com/vod/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(t, ch)
	if len(scenes) != 1 || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("scenes=%d errs=%v, want the scene plus one parse error", len(scenes), errs)
	}
}
