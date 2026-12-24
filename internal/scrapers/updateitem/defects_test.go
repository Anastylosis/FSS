package updateitem

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// page2Marker appears in every detail URL of the second listing page.
const page2Marker = "p2-"

// perPage is the number of cards in the listing fixture.
const perPage = 2

type defectSrv struct {
	s       *Scraper
	url     string
	mu      sync.Mutex
	details map[string]int
}

// newDefectSrv serves pages (any other page is empty) and a detail page for
// every scene except those failDetail rejects, which get a 404.
func newDefectSrv(t *testing.T, pages map[int][]byte, failDetail func(uri string) bool) *defectSrv {
	t.Helper()
	detail := readFixture(t, "detail_lsx.html")
	d := &defectSrv{details: map[string]int{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/updates/") {
			d.mu.Lock()
			d.details[r.URL.RequestURI()]++
			d.mu.Unlock()
			if failDetail != nil && failDetail(r.URL.RequestURI()) {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(detail)
			return
		}
		n, _ := strconv.Atoi(listPage(r.URL.Path))
		if body, ok := pages[n]; ok {
			_, _ = w.Write(body)
			return
		}
		_, _ = w.Write([]byte("<html><body></body></html>"))
	}))
	t.Cleanup(srv.Close)
	d.url = srv.URL
	d.s = newScraper(siteByID(t, "lesbiansexuality"))
	d.s.base = srv.URL
	d.s.Client = srv.Client()
	return d
}

func (d *defectSrv) run(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	d.mu.Lock()
	clear(d.details)
	d.mu.Unlock()
	return d.s.ListScenes(context.Background(), d.url, o)
}

func defectPages(t *testing.T) (page1, page2 []byte) {
	t.Helper()
	page1 = readFixture(t, "listing_lsx.html")
	p := strings.ReplaceAll(string(page1), "/updates/", "/updates/p2-")
	page2 = []byte(thumbStemRe.ReplaceAllString(p, "9${1}-${2}x."))
	return page1, page2
}

// blankTitles empties every card title in a listing.
func blankTitles(b []byte) []byte {
	return titleBlankRe.ReplaceAll(b, []byte("${1}${2}"))
}

func collectAll(ch <-chan scraper.SceneResult) (scenes []models.Scene, errs []error) {
	for r := range ch {
		if r.Err != nil {
			errs = append(errs, r.Err)
		}
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r.Scene)
		}
	}
	return scenes, errs
}

func TestKnownScenesRoundTripSkipsDetail(t *testing.T) {
	p1, p2 := defectPages(t)
	d := newDefectSrv(t, map[int][]byte{1: p1, 2: p2}, nil)

	first := testutil.KnownRoundTrip(t, d.run, scraper.ListOpts{})
	if len(first) != 2*perPage {
		t.Fatalf("first run emitted %d scenes, want %d", len(first), 2*perPage)
	}
	// The last run knew first[0]: only the other cards of its page are fetched.
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.details[strings.TrimPrefix(first[0].URL, d.url)] != 0 {
		t.Errorf("detail requested for stored scene %s: %v", first[0].ID, d.details)
	}
	if len(d.details) != perPage-1 {
		t.Errorf("one known: %d detail requests, want the other %d on its page: %v", len(d.details), perPage-1, d.details)
	}
}

// A stored scene whose detail page is gone must cost no request, no error
// and no scene.
func TestStoredSceneWithBrokenDetailIsQuiet(t *testing.T) {
	p1, p2 := defectPages(t)
	d := newDefectSrv(t, map[int][]byte{1: p1, 2: p2}, nil)
	ch, err := d.run(scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	first, errs := collectAll(ch)
	if len(first) != 2*perPage || len(errs) != 0 {
		t.Fatalf("first run: %d scenes, errors %v", len(first), errs)
	}
	stored := first[0]
	gone := strings.TrimPrefix(stored.URL, d.url)

	d = newDefectSrv(t, map[int][]byte{1: p1, 2: p2}, func(uri string) bool { return uri == gone })
	known := map[scraper.SceneKey]bool{{SiteID: stored.SiteID, ID: stored.ID}: true}
	ch, err = d.run(scraper.ListOpts{KnownScenes: known})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collectAll(ch)
	if len(errs) != 0 {
		t.Errorf("errors for a stored scene: %v", errs)
	}
	d.mu.Lock()
	if d.details[gone] != 0 {
		t.Errorf("detail requested for stored scene %s", stored.ID)
	}
	d.mu.Unlock()
	for _, sc := range scenes {
		if sc.ID == stored.ID {
			t.Errorf("stored scene %s was emitted", sc.ID)
		}
		if sc.DetailMissing {
			t.Errorf("scene %s marked DetailMissing", sc.ID)
		}
	}
}

func isPage2(uri string) bool { return strings.Contains(uri, page2Marker) }

// A page whose cards all drop must not end the walk.
func TestAllDroppedPageContinuesTheWalk(t *testing.T) {
	p1, p2 := defectPages(t)
	d := newDefectSrv(t, map[int][]byte{1: blankTitles(p1), 2: p2}, func(uri string) bool { return !isPage2(uri) })
	ch, err := d.run(scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collectAll(ch)
	if len(scenes) != perPage {
		t.Fatalf("got %d scenes, want page 2's %d", len(scenes), perPage)
	}
	for _, sc := range scenes {
		if sc.DetailMissing || !isPage2(sc.URL) {
			t.Errorf("unexpected scene %s (%s), DetailMissing=%v", sc.ID, sc.URL, sc.DetailMissing)
		}
	}
	if len(errs) != perPage {
		t.Errorf("got %d errors, want one per dropped scene of page 1: %v", len(errs), errs)
	}
}

// A card without a title is not worth keeping when its detail fails: the
// error is reported alone.
func TestEmptyTitleWithFailedDetailIsOnlyAnError(t *testing.T) {
	p1, _ := defectPages(t)
	d := newDefectSrv(t, map[int][]byte{1: blankTitles(p1)}, func(string) bool { return true })
	ch, err := d.run(scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collectAll(ch)
	if len(scenes) != 0 {
		t.Errorf("got %d scenes, want none: %+v", len(scenes), scenes)
	}
	if len(errs) != perPage {
		t.Errorf("got %d errors, want exactly one per card: %v", len(errs), errs)
	}
}

var (
	titleBlankRe = regexp.MustCompile(`(?s)(<h4>.*?<a[^>]*>)\s*.*?\s*(</a>)`)
	thumbStemRe  = regexp.MustCompile(`(\d+)-(\d)x\.`)
	pageNumRe    = regexp.MustCompile(`movies_(\d+)_d`)
)

func listPage(path string) string {
	if m := pageNumRe.FindStringSubmatch(path); m != nil {
		return m[1]
	}
	return "0"
}
