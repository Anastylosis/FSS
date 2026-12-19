package tainster

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func scrape(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	s := New()
	s.Client = ts.Client()
	s.baseURL = ts.URL
	ch, err := s.ListScenes(context.Background(), ts.URL+"/videos/all", opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

var lastPageLi = regexp.MustCompile(`(?m)^.*last-page.*$`)

// A known first card must not hide the second card of its page, and the known
// card's detail page is never requested.
func TestKnownFirstCardFinishesPage(t *testing.T) {
	var knownDetail atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/movie/12345/"):
			knownDetail.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		case strings.Contains(r.URL.Path, "/movie/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, listingHTML)
		}
	}))
	defer ts.Close()

	known := map[scraper.SceneKey]bool{{SiteID: "tainster", ID: "12345"}: true}
	ids := map[string]bool{}
	stopped := false
	for _, r := range scrape(t, ts, scraper.ListOpts{KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			ids[r.Scene.ID] = true
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || !ids["12346"] || !stopped {
		t.Errorf("ids = %v stopped = %v, want only 12346 and StoppedEarly", ids, stopped)
	}
	if knownDetail.Load() != 0 {
		t.Error("detail page of a known scene was fetched")
	}
}

// A listing that serves the same page for every page number ends on the
// repeat, and no scene is sent twice.
func TestRepeatedListingPageEndsWalk(t *testing.T) {
	var mu sync.Mutex
	listings := 0
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			_, _ = fmt.Fprint(w, detailHTML)
			return
		}
		mu.Lock()
		listings++
		n := listings
		mu.Unlock()
		if n > 30 {
			_, _ = fmt.Fprint(w, "<html></html>")
			return
		}
		_, _ = fmt.Fprint(w, lastPageLi.ReplaceAllString(listingHTML, ""))
	}))
	defer ts.Close()

	seen := map[string]int{}
	for _, r := range scrape(t, ts, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			seen[r.Scene.ID]++
		}
	}
	for id, n := range seen {
		if n != 1 {
			t.Errorf("scene %s sent %d times", id, n)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if listings > 3 {
		t.Errorf("made %d listing requests, want the walk to stop on the repeat", listings)
	}
}

// A detail failure is one marked scene carrying the error, not a second,
// unmarked scene next to a bare error.
func TestFailedDetailIsOneMarkedScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	for _, r := range scrape(t, ts, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindError:
			if strings.Contains(r.Err.Error(), "detail") {
				t.Errorf("standalone detail error: %v", r.Err)
			}
		case scraper.KindScene:
			if !r.Scene.DetailMissing || r.Err == nil {
				t.Errorf("scene %s not marked with its error", r.Scene.ID)
			}
		}
	}
}

// A date that does not parse is reported and the scene kept.
func TestBadDateIsReported(t *testing.T) {
	bad := strings.Replace(detailHTML, "15 May 2026", "31 Foo 2026", 1)
	if bad == detailHTML {
		t.Fatal("fixture has no date to replace")
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			_, _ = fmt.Fprint(w, bad)
			return
		}
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	scenes, errs := 0, 0
	for _, r := range scrape(t, ts, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes == 0 || errs != scenes {
		t.Errorf("scenes = %d errors = %d, want one error per scene", scenes, errs)
	}
}

func scrapeURL(t *testing.T, ts *httptest.Server, studioURL string, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	s := New()
	s.Client = ts.Client()
	s.baseURL = ts.URL
	ch, err := s.ListScenes(context.Background(), studioURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

func kinds(rs []scraper.SceneResult, k scraper.ResultKind) (n int) {
	for _, r := range rs {
		if r.Kind == k {
			n++
		}
	}
	return n
}

// Cards that never parse and no pager must not walk forever.
func TestUnparseableCardsEndWithParseError(t *testing.T) {
	var listings atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if listings.Add(1) > 50 {
			_, _ = fmt.Fprint(w, "<html></html>")
			return
		}
		_, _ = fmt.Fprint(w, `<figure class=" video_item "><p>no link</p></figure><!-- video block end -->`)
	}))
	defer ts.Close()
	got := scrape(t, ts, scraper.ListOpts{})
	if kinds(got, scraper.KindError) != 1 || listings.Load() != 3 {
		t.Errorf("errors = %d, listing requests = %d, want 1 and 3", kinds(got, scraper.KindError), listings.Load())
	}
}

type panicTransport struct{ next http.RoundTripper }

func (p panicTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	if strings.Contains(r.URL.Path, "/movie/12345/") {
		panic("boom")
	}
	return p.next.RoundTrip(r)
}

// A panic in a pool worker becomes an Error and the other scene still arrives.
func TestWorkerPanicBecomesError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			_, _ = fmt.Fprint(w, detailHTML)
			return
		}
		_, _ = fmt.Fprint(w, lastPageLi.ReplaceAllString(listingHTML, ""))
	}))
	defer ts.Close()
	s := New()
	s.Client = &http.Client{Transport: panicTransport{ts.Client().Transport}}
	s.baseURL = ts.URL
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/videos/all", scraper.ListOpts{Workers: 1})
	var got []scraper.SceneResult
	for r := range ch {
		got = append(got, r)
	}
	if kinds(got, scraper.KindScene) != 1 || kinds(got, scraper.KindError) != 1 {
		t.Errorf("results = %+v", got)
	}
}

// A 404 before the page the pager named is a failure, not the end.
func TestListing404BeforePagerLastPageIsError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/movie/") {
			_, _ = fmt.Fprint(w, detailHTML)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = fmt.Fprint(w, listingHTML) // pager says 3 pages
			return
		}
		http.NotFound(w, r)
	}))
	defer ts.Close()
	got := scrape(t, ts, scraper.ListOpts{})
	if kinds(got, scraper.KindScene) != 2 || kinds(got, scraper.KindError) != 1 {
		t.Errorf("results = %+v", got)
	}
}

const seriesPage = `<a href="/Series-Vol-1" class="item--link"></a><a href="/Series-Vol-2" class="item--link"></a><li class="last-page"><a href="?page=1">1</a></li>`

// A stored scene listed in a second sub-channel counts as known there, so that
// sub-channel's walk ends at its first page.
func TestSeriesKnownSceneInSecondSubChannelStopsIt(t *testing.T) {
	var vol2pages atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/channel/"):
			_, _ = fmt.Fprint(w, seriesPage)
		case strings.Contains(r.URL.Path, "/movie/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			if r.URL.Path == "/Series-Vol-2" {
				vol2pages.Add(1)
			}
			p, _ := strconv.Atoi(r.URL.Query().Get("page"))
			// Both sub-channels list scene 12345 first, then fresh ones.
			_, _ = fmt.Fprint(w, strings.ReplaceAll(strings.ReplaceAll(listingHTML, "12346", fmt.Sprint(20000+p+len(r.URL.Path))), "?page=3", "?page=9"))
		}
	}))
	defer ts.Close()
	known := map[scraper.SceneKey]bool{{SiteID: "tainster", ID: "12345"}: true}
	scrapeURL(t, ts, "https://www.sinx.com/channel/Series/all", scraper.ListOpts{KnownScenes: known})
	if vol2pages.Load() != 1 {
		t.Errorf("Series-Vol-2 pages walked = %d, want 1", vol2pages.Load())
	}
}

func TestKnownScenesRoundTripEveryMode(t *testing.T) {
	var details atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/channel/"):
			_, _ = fmt.Fprint(w, `<a href="/Series-Vol-1" class="item--link"></a><li class="last-page"><a href="?page=1">1</a></li>`)
		case strings.Contains(r.URL.Path, "/movie/"):
			details.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, listingHTML)
		}
	}))
	defer ts.Close()
	for _, path := range []string{"/videos/all", "/Some-Channel", "/channel/Series/all", "/girls/40-Jane-Doe", "/tag/1-party"} {
		first := scrapeURL(t, ts, "https://www.sinx.com"+path, scraper.ListOpts{})
		known := map[scraper.SceneKey]bool{}
		for _, r := range first {
			if r.Kind == scraper.KindScene {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
		}
		if len(known) != 2 {
			t.Fatalf("%s: first run emitted %d scenes", path, len(known))
		}
		details.Store(0)
		got := scrapeURL(t, ts, "https://www.sinx.com"+path, scraper.ListOpts{KnownScenes: known})
		if kinds(got, scraper.KindScene) != 0 || kinds(got, scraper.KindStoppedEarly) != 1 || details.Load() != 0 {
			t.Errorf("%s: results = %+v, details = %d", path, got, details.Load())
		}
	}
}
