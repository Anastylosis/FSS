package julesjordanutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func collectAll(t *testing.T, ch <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

func TestKnownSceneAskedBySiteIDFinishesPageWithoutDetailRequest(t *testing.T) {
	var mu sync.Mutex
	var detailPaths []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/scenes/") {
			mu.Lock()
			detailPaths = append(detailPaths, r.URL.Path)
			mu.Unlock()
			_, _ = fmt.Fprint(w, detailTpl)
			return
		}
		if r.URL.Path == "/categories/movies_1_d.html" {
			_, _ = w.Write(buildListingPage("", []int{1, 2, 3, 4}))
			return
		}
		_, _ = fmt.Fprint(w, "<div>empty</div>")
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test-jj", ID: "scene-2"}: true},
		Delay:       time.Millisecond,
	})
	scenes, errs, stopped := collectAll(t, ch)
	if len(errs) != 0 || !stopped || len(scenes) != 3 {
		t.Fatalf("scenes=%d errs=%v stopped=%v, want 3 scenes, no errors, stopped", len(scenes), errs, stopped)
	}
	for _, p := range detailPaths {
		if strings.Contains(p, "scene-2_") {
			t.Errorf("detail requested for a known scene: %s", p)
		}
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "scene-2_vids"):
			http.Error(w, "gone", http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			_, _ = fmt.Fprint(w, detailTpl)
		case r.URL.Path == "/categories/movies_1_d.html":
			_, _ = w.Write(buildListingPage("", []int{1, 2}))
		default:
			_, _ = fmt.Fprint(w, "<div>empty</div>")
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{Delay: time.Millisecond})
	scenes, _, _ := collectAll(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (the failed one kept)", len(scenes))
	}
	for _, r := range scenes {
		if r.Scene.ID == "scene-2" {
			if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title != "Scene 2" {
				t.Errorf("scene-2 = %+v err=%v, want listing fields, DetailMissing and an error", r.Scene, r.Err)
			}
		}
	}
}

func TestEmptyFirstPageIsAParseErrorOnlyForTheWholeCatalogue(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<div>empty</div>")
	}))
	defer ts.Close()
	s := newTestScraper(ts)

	for _, tc := range []struct {
		url     string
		wantErr bool
	}{
		{ts.URL + "/categories/movies.html", true},
		{ts.URL + "/categories/other.html", false},
		{ts.URL + "/models/nobody.html", false},
	} {
		ch, _ := s.ListScenes(context.Background(), tc.url, scraper.ListOpts{Delay: time.Millisecond})
		_, errs, _ := collectAll(t, ch)
		if (len(errs) > 0) != tc.wantErr {
			t.Errorf("%s: errors = %v, want error=%v", tc.url, errs, tc.wantErr)
		}
	}
}

func TestDVDWalkAsksKnownBySiteIDAndDropsFailedDetail(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/dvds/dvds.html":
			_, _ = fmt.Fprint(w, `<a href="/dvds/d.html" class="dvd-listing-card">
<div class="dvd-listing-bar"><span class="dvd-listing-name">D</span></div></a>`)
		case r.URL.Path == "/dvds/d.html":
			_, _ = fmt.Fprint(w, `<a href="/scenes/stored_vids.html">x</a><a href="/scenes/broken_vids.html">x</a><a href="/scenes/fine_vids.html">x</a>`)
		case strings.Contains(r.URL.Path, "broken_vids"):
			http.Error(w, "gone", http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			_, _ = fmt.Fprint(w, detailTpl)
		default:
			_, _ = fmt.Fprint(w, "<div>empty</div>")
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/dvds/dvds.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test-jj", ID: "stored"}: true},
		Delay:       time.Millisecond,
	})
	scenes, errs, stopped := collectAll(t, ch)
	if !stopped || len(scenes) != 1 || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v stopped=%v, want 1 scene, 1 error (broken has no title to keep), stopped", len(scenes), errs, stopped)
	}
	if scenes[0].Scene.ID != "fine" {
		t.Errorf("scene = %q, want fine (stored skipped, broken sent as an error only)", scenes[0].Scene.ID)
	}
}

func TestClassicPagerIgnoresAnEarlierWidget(t *testing.T) {
	body := []byte(`<div class="widget">Page 1 of 1</div><div class="page_totals">Page 2 of 40</div>`)
	if got := extractMaxPageClassic(body); got != 40 {
		t.Errorf("got %d, want 40", got)
	}
	// Without the pager's class the last match, below the cards, is used.
	if got := extractMaxPageClassic([]byte(`Page 1 of 1 ... Page 3 of 9`)); got != 9 {
		t.Errorf("got %d, want 9", got)
	}
}

func TestDVDFirstRequestIsNotDelayed(t *testing.T) {
	var first atomic.Int64
	start := time.Now()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		first.CompareAndSwap(0, int64(time.Since(start)))
		_, _ = fmt.Fprint(w, "<div>empty</div>")
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/dvds/dvds.html", scraper.ListOpts{Delay: 400 * time.Millisecond})
	collectAll(t, ch)
	if d := time.Duration(first.Load()); d > 200*time.Millisecond {
		t.Errorf("first request came after %v, want none of the delay", d)
	}
}

func TestKnownScenesRoundTripEveryMode(t *testing.T) {
	for name, path := range map[string]string{
		"catalogue": "/categories/movies.html",
		"category":  "/categories/other_1_d.html",
		"model":     "/models/test-model.html",
		"dvd":       "/dvds/dvds.html",
	} {
		t.Run(name, func(t *testing.T) {
			var details atomic.Int32
			inner := newTestServer([][]int{{100, 200}})
			defer inner.Close()
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(r.URL.Path, "/scenes/") {
					details.Add(1)
				}
				inner.Config.Handler.ServeHTTP(w, r)
			}))
			defer ts.Close()
			s := newTestScraper(ts)
			run := func(opts scraper.ListOpts) ([]scraper.SceneResult, []error, bool) {
				opts.Delay = time.Millisecond
				ch, _ := s.ListScenes(context.Background(), ts.URL+path, opts)
				return collectAll(t, ch)
			}
			first, errs, _ := run(scraper.ListOpts{})
			if len(first) == 0 || len(errs) != 0 {
				t.Fatalf("first run: %d scenes, errs %v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			before := details.Load()
			scenes, errs, stopped := run(scraper.ListOpts{KnownScenes: known})
			if len(scenes) != 0 || len(errs) != 0 || !stopped || details.Load() != before {
				t.Errorf("scenes=%d errs=%v stopped=%v detail requests=%d", len(scenes), errs, stopped, details.Load()-before)
			}
		})
	}
}
