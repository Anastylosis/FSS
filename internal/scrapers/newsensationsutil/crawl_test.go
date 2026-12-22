package newsensationsutil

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

type walkResult struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

func runWalk(t *testing.T, url string, cfg SiteConfig, opts scraper.ListOpts) walkResult {
	t.Helper()
	s := New(cfg)
	opts.Delay = time.Millisecond
	opts.Workers = 1
	ch, err := s.ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var r walkResult
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			r.scenes = append(r.scenes, res)
			if res.Err != nil {
				r.errs = append(r.errs, res.Err)
			}
		case scraper.KindError:
			r.errs = append(r.errs, res.Err)
		case scraper.KindStoppedEarly:
			r.stopped = true
		}
	}
	return r
}

// A known scene is skipped before its detail request, asked under the scraper's
// own SiteID.
func TestKnownSceneNoDetailRequest(t *testing.T) {
	var base string
	var mu sync.Mutex
	var details []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/categories/movies_1_d") {
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{100, 200}))
			return
		}
		if strings.Contains(r.URL.Path, "/updates/") {
			mu.Lock()
			details = append(details, r.URL.Path)
			mu.Unlock()
			_, _ = fmt.Fprintf(w, detailPageTpl, 1)
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()
	base = ts.URL
	cfg := testCfg
	cfg.SiteBase = ts.URL

	r := runWalk(t, ts.URL+"/tour_ts/categories/movies_1_d.html", cfg, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: cfg.SiteID, ID: "200"}: true},
	})
	if !r.stopped || len(r.scenes) != 1 || r.scenes[0].Scene.ID != "100" {
		t.Fatalf("stopped=%v scenes=%d", r.stopped, len(r.scenes))
	}
	for _, d := range details {
		if strings.Contains(d, "scene-200") {
			t.Errorf("detail requested for known scene: %s", d)
		}
	}
}

// A failed detail page keeps the scene with its listing fields and reports
// the error.
func TestFailedDetailKeepsScene(t *testing.T) {
	var base string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/models/") {
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{100}))
			return
		}
		http.Error(w, "boom", http.StatusNotFound)
	}))
	defer ts.Close()
	base = ts.URL
	cfg := testCfg
	cfg.SiteBase = ts.URL

	r := runWalk(t, ts.URL+"/tour_ts/models/x.html", cfg, scraper.ListOpts{})
	if len(r.scenes) != 1 || len(r.errs) == 0 {
		t.Fatalf("scenes=%d errs=%v", len(r.scenes), r.errs)
	}
	sc := r.scenes[0].Scene
	if sc.ID != "100" || sc.Title != "Scene 100 Title" || sc.Studio != cfg.StudioName {
		t.Errorf("listing fields lost: %+v", sc)
	}
}

// A failed listing page is an error, not a silent end.
func TestFailedListingPageIsError(t *testing.T) {
	var base string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d"):
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{100}))
		case strings.Contains(r.URL.Path, "/updates/"):
			_, _ = fmt.Fprintf(w, detailPageTpl, 100)
		default:
			http.Error(w, "down", http.StatusInternalServerError)
		}
	}))
	defer ts.Close()
	base = ts.URL
	cfg := testCfg
	cfg.SiteBase = ts.URL

	r := runWalk(t, ts.URL+"/tour_ts/categories/movies_1_d.html", cfg, scraper.ListOpts{})
	if len(r.errs) == 0 {
		t.Error("page 2 failure was swallowed")
	}
}

// A CMS that clamps past-the-end pages to the last one must not loop.
func TestClampedPagesTerminate(t *testing.T) {
	var base string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/categories/"):
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{100, 200}))
		case strings.Contains(r.URL.Path, "/updates/"):
			_, _ = fmt.Fprintf(w, detailPageTpl, 1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	base = ts.URL
	cfg := testCfg
	cfg.SiteBase = ts.URL

	done := make(chan walkResult, 1)
	go func() { done <- runWalk(t, ts.URL+"/tour_ts/categories/movies_1_d.html", cfg, scraper.ListOpts{}) }()
	select {
	case r := <-done:
		if len(r.scenes) != 2 {
			t.Errorf("got %d scenes, want 2", len(r.scenes))
		}
	case <-time.After(20 * time.Second):
		t.Fatal("walk did not terminate")
	}
}

// The walk ends on the raw block count: a page whose blocks all fail to parse
// does not end it.
func TestEndsOnRawCount(t *testing.T) {
	var base string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d"):
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{100}))
		case strings.Contains(r.URL.Path, "movies_2_d"):
			_, _ = fmt.Fprint(w, `<div class="videothumb_555">no title link</div>`)
		case strings.Contains(r.URL.Path, "movies_3_d"):
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{300}))
		case strings.Contains(r.URL.Path, "/categories/"):
			_, _ = fmt.Fprint(w, "<html></html>")
		case strings.Contains(r.URL.Path, "/updates/"):
			_, _ = fmt.Fprintf(w, detailPageTpl, 1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	base = ts.URL
	cfg := testCfg
	cfg.SiteBase = ts.URL

	r := runWalk(t, ts.URL+"/tour_ts/categories/movies_1_d.html", cfg, scraper.ListOpts{})
	if len(r.scenes) != 2 {
		t.Fatalf("got %d scenes, want 2 (page 3 reached)", len(r.scenes))
	}
}

// An empty first page of the main listing is a parse error; of a model page it
// is not.
func TestEmptyFirstPageOfMainListing(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer ts.Close()
	cfg := testCfg
	cfg.SiteBase = ts.URL

	r := runWalk(t, ts.URL+"/tour_ts/categories/movies_1_d.html", cfg, scraper.ListOpts{})
	if len(r.errs) == 0 {
		t.Error("empty main listing should be an error")
	}
}

// pagedServer serves one scene per listing page for the given category and
// sort, a model page with the same ids, and counts detail requests.
func pagedServer(t *testing.T, ids []int, detail *atomic.Int32) (*httptest.Server, SiteConfig) {
	t.Helper()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var page int
		switch {
		case strings.Contains(r.URL.Path, "/models/"):
			_, _ = fmt.Fprint(w, buildVideoBlocks(ts.URL, ids))
		case strings.Contains(r.URL.Path, "/categories/"):
			if _, err := fmt.Sscanf(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], "movies_%d_", &page); err != nil {
				if _, err := fmt.Sscanf(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], "tag_%d_", &page); err != nil {
					http.NotFound(w, r)
					return
				}
			}
			if page >= 1 && page <= len(ids) {
				_, _ = fmt.Fprint(w, buildVideoBlocks(ts.URL, ids[page-1:page]))
				return
			}
			_, _ = fmt.Fprint(w, "<html></html>")
		case strings.Contains(r.URL.Path, "/updates/"):
			detail.Add(1)
			_, _ = fmt.Fprintf(w, detailPageTpl, 1)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	cfg := testCfg
	cfg.SiteBase = ts.URL
	return ts, cfg
}

func TestUnorderedSortWalksPastStoredPagesWithoutFetchingThem(t *testing.T) {
	var detail atomic.Int32
	ts, cfg := pagedServer(t, []int{10, 20, 30, 40, 50, 60}, &detail)
	known := map[scraper.SceneKey]bool{}
	for _, id := range []string{"20", "30", "40", "50"} {
		known[scraper.SceneKey{SiteID: cfg.SiteID, ID: id}] = true
	}
	r := runWalk(t, ts.URL+"/tour_ts/categories/movies_1_n.html", cfg, scraper.ListOpts{KnownScenes: known})
	if len(r.errs) != 0 || len(r.scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v, want the two unstored ones past four stored pages", len(r.scenes), r.errs)
	}
	if got := int(detail.Load()); got != 2 {
		t.Errorf("%d detail requests, want 2", got)
	}
}

func TestKnownScenesRoundTripEveryMode(t *testing.T) {
	modes := []struct {
		name        string
		path        string
		wantStopped bool
	}{
		{"catalogue", "/tour_ts/categories/movies_1_d.html", true},
		{"category", "/tour_ts/categories/tag_1_d.html", true},
		{"model", "/tour_ts/models/x.html", true},
		{"alphabetical walk", "/tour_ts/categories/movies_1_n.html", false},
	}
	for _, m := range modes {
		t.Run(m.name, func(t *testing.T) {
			var detail atomic.Int32
			ts, cfg := pagedServer(t, []int{10, 20}, &detail)
			first := runWalk(t, ts.URL+m.path, cfg, scraper.ListOpts{})
			if len(first.scenes) != 2 {
				t.Fatalf("first run emitted %d scenes (errs %v)", len(first.scenes), first.errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, sc := range first.scenes {
				known[scraper.SceneKey{SiteID: sc.Scene.SiteID, ID: sc.Scene.ID}] = true
			}
			before := int(detail.Load())
			r := runWalk(t, ts.URL+m.path, cfg, scraper.ListOpts{KnownScenes: known})
			if len(r.scenes) != 0 || len(r.errs) != 0 || r.stopped != m.wantStopped || int(detail.Load()) != before {
				t.Errorf("scenes=%d errs=%v stopped=%v (want %v) detail requests=%d", len(r.scenes), r.errs, r.stopped, m.wantStopped, int(detail.Load())-before)
			}
		})
	}
}

func TestUnorderedSortEndsWithErrorOnEndlessStoredPages(t *testing.T) {
	old := maxUnorderedPages
	maxUnorderedPages = 15
	t.Cleanup(func() { maxUnorderedPages = old })
	var pages atomic.Int32
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var page int
		if _, err := fmt.Sscanf(r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], "movies_%d_", &page); err != nil {
			http.NotFound(w, r)
			return
		}
		pages.Add(1)
		_, _ = fmt.Fprint(w, buildVideoBlocks(ts.URL, []int{page}))
	}))
	defer ts.Close()
	cfg := testCfg
	cfg.SiteBase = ts.URL
	known := map[scraper.SceneKey]bool{}
	for id := 1; id <= 1000; id++ {
		known[scraper.SceneKey{SiteID: cfg.SiteID, ID: fmt.Sprint(id)}] = true
	}

	r := runWalk(t, ts.URL+"/tour_ts/categories/movies_1_n.html", cfg, scraper.ListOpts{KnownScenes: known})
	if len(r.errs) != 1 || scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", r.errs)
	}
	if got := pages.Load(); got > 20 {
		t.Errorf("%d page requests, want at most the cap of 15", got)
	}
}

// An unreadable date reports once and keeps the scene complete and unmarked.
func TestUnreadableDateIsReported(t *testing.T) {
	var base string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/models/") {
			_, _ = fmt.Fprint(w, buildVideoBlocks(base, []int{100, 200}))
			return
		}
		page := fmt.Sprintf(detailPageTpl, 1)
		if strings.Contains(r.URL.Path, "scene-200") {
			page = strings.Replace(page, "05/01/2026", "13/45/2026", 1)
		}
		_, _ = fmt.Fprint(w, page)
	}))
	defer ts.Close()
	base = ts.URL
	cfg := testCfg
	cfg.SiteBase = ts.URL

	r := runWalk(t, ts.URL+"/tour_ts/models/x.html", cfg, scraper.ListOpts{})
	if len(r.scenes) != 2 || len(r.errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want 2 and 1", len(r.scenes), r.errs)
	}
	if scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("error %v is not a parse failure", r.errs[0])
	}
	for _, res := range r.scenes {
		if res.Scene.DetailMissing || res.Scene.Description == "" {
			t.Errorf("scene %s not complete and unmarked: %+v", res.Scene.ID, res.Scene)
		}
	}
}
