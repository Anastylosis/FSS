package fpnutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func runAll(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	out := make(chan scraper.SceneResult)
	go s.Run(context.Background(), url, opts, out)
	var all []scraper.SceneResult
	for r := range out {
		all = append(all, r)
	}
	return all
}

func testScraper(ts *httptest.Server) *Scraper {
	return &Scraper{Client: ts.Client(), cfg: SiteConfig{SiteID: "test", SiteBase: ts.URL, StudioName: "Test"}}
}

// A known first card is skipped without its detail request, the rest of the
// page is still scraped, and StoppedEarly follows.
func TestRunKnownCardSkippedPageFinished(t *testing.T) {
	var firstDetail atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/porn-categories/movies/":
			_, _ = fmt.Fprint(w, sampleCard+sampleCard2+`<a href="?page=2">2</a>`)
		case "/trailers/Naomis-Ass-Filled-With-Cum/":
			firstDetail.Add(1)
			_, _ = fmt.Fprint(w, sampleDetail)
		case "/trailers/Second-Scene-Slug/":
			_, _ = fmt.Fprint(w, sampleDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	res := runAll(t, testScraper(ts), ts.URL, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test", ID: "10803"}: true},
		Workers:     1,
	})
	var ids []string
	stopped := false
	var totals []int
	for _, r := range res {
		switch r.Kind {
		case scraper.KindTotal:
			totals = append(totals, r.Total)
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || ids[0] != "11010" || !stopped {
		t.Errorf("ids = %v stopped = %v, want [11010] true", ids, stopped)
	}
	if firstDetail.Load() != 0 {
		t.Error("detail requested for a known scene")
	}
	if len(totals) != 1 || totals[0] != 2*pageSize {
		t.Errorf("totals = %v, want [%d] (a pager reaching page 2 times a full page)", totals, 2*pageSize)
	}
}

func TestRunFailedDetailKeepsListingScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/porn-categories/movies/" {
			_, _ = fmt.Fprint(w, sampleCard)
			return
		}
		http.Error(w, "boom", http.StatusNotFound)
	}))
	defer ts.Close()

	var res []scraper.SceneResult
	for _, r := range runAll(t, testScraper(ts), ts.URL, scraper.ListOpts{Workers: 1}) {
		if r.Kind != scraper.KindTotal {
			res = append(res, r)
		}
	}
	if len(res) != 1 || res[0].Kind != scraper.KindScene || res[0].Err == nil {
		t.Fatalf("results = %+v, want one scene carrying an error", res)
	}
	sc := res[0].Scene
	if !sc.DetailMissing || sc.ID != "10803" || sc.Title != "Naomi's Ass Filled With Cum" || len(sc.Performers) != 2 {
		t.Errorf("scene = %+v", sc)
	}
}

// A CMS that clamps past-the-end pages keeps offering a next link.
func TestRunClampedPagesTerminate(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/porn-categories/movies/":
			_, _ = fmt.Fprint(w, sampleCard+`<a href="?page=999">x</a>`)
		default:
			_, _ = fmt.Fprint(w, sampleDetail)
		}
	}))
	defer ts.Close()

	res := runAll(t, testScraper(ts), ts.URL, scraper.ListOpts{Workers: 1})
	n := 0
	for _, r := range res {
		if r.Kind == scraper.KindScene {
			n++
		}
	}
	if n != 1 {
		t.Errorf("scenes = %d, want 1", n)
	}
}

func TestRunListingFailureIsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusNotFound)
	}))
	defer ts.Close()

	res := runAll(t, testScraper(ts), ts.URL, scraper.ListOpts{Workers: 1})
	if len(res) != 1 || res[0].Kind != scraper.KindError {
		t.Errorf("results = %+v, want one error", res)
	}
}

func TestRunEmptyFullCatalogueIsParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer ts.Close()

	res := runAll(t, testScraper(ts), ts.URL, scraper.ListOpts{Workers: 1})
	if len(res) != 1 || res[0].Kind != scraper.KindError {
		t.Fatalf("results = %+v, want one error", res)
	}
	// A category may legitimately be empty.
	res = runAll(t, testScraper(ts), ts.URL+"/porn-categories/anal/", scraper.ListOpts{Workers: 1})
	if len(res) != 0 {
		t.Errorf("empty category results = %+v, want none", res)
	}
}
