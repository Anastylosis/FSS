package clipscom

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const studioURL = "https://www.clips.com/JayneCobb"

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for u, want := range map[string]bool{
		"https://www.clips.com/JayneCobb":                    true,
		"https://clips.com/JayneCobb":                        true,
		"http://www.clips.com/JayneCobb/":                    true,
		"https://www.clips.com/JayneCobb?page=2":             true,
		"https://www.clips.com/JayneCobb?categories=cuckold": true,
		"https://www.clips.com/H-F-W":                        true,
		"https://www.clips.com":                              false,
		"https://www.clips.com/":                             false,
		"https://www.clips.com/stores":                       false,
		"https://www.clips.com/categories":                   false,
		"https://www.clips.com/Categories":                   false,
		"https://www.clips.com/new-clips":                    false,
		"https://www.clips.com/terms-of-service":             false,
		"https://www.clips.com/favicon.ico":                  false,
		"https://www.clips.com/clips/67725-ass-obsession":    false,
		"https://www.clips.com/JayneCobb/store-plus":         false,
		"https://www.clips.com/r/E8PhYw":                     false,
		"https://www.clips.com.evil.invalid/JayneCobb":       false,
		"https://notclips.com/JayneCobb":                     false,
		"https://clips4sale.com/studio/1234/name":            false,
		"https://www.clips.com/performers":                   false,
	} {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

type fixtureServer struct {
	mu    sync.Mutex
	paths []string
}

func (fs *fixtureServer) requests() []string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	return append([]string(nil), fs.paths...)
}

// newServer serves one fixture per page number; the two Baal pages are
// rewritten to report two pages in total instead of the live twelve.
func newServer(t *testing.T, pages map[string]string, fs *fixtureServer) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fs.mu.Lock()
		fs.paths = append(fs.paths, r.URL.RequestURI())
		fs.mu.Unlock()
		page := r.URL.Query().Get("page")
		if page == "" {
			page = "1"
		}
		name, ok := pages[r.URL.Path+"#"+page]
		if !ok {
			http.NotFound(w, r)
			return
		}
		body := string(fixture(t, name))
		body = strings.ReplaceAll(body, `\"last_page\":12`, `\"last_page\":2`)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	return ts
}

func testScraper(ts *httptest.Server) *Scraper {
	s := New()
	s.siteBase = ts.URL
	return s
}

func collect(t *testing.T, ch <-chan scraper.SceneResult) ([]models.Scene, []error) {
	t.Helper()
	var scenes []models.Scene
	var errs []error
	for r := range ch {
		switch {
		case r.Err != nil:
			errs = append(errs, r.Err)
		case r.Scene.ID != "":
			scenes = append(scenes, r.Scene)
		}
	}
	return scenes, errs
}

func TestParseListingJoinsFlightChunks(t *testing.T) {
	data, err := parseListing(fixture(t, "jayne.html"))
	if err != nil {
		t.Fatal(err)
	}
	if len(data.Clips) != 3 || data.Pagination.Total != 33 || data.Pagination.LastPage != 1 {
		t.Fatalf("clips=%d pagination=%+v", len(data.Clips), data.Pagination)
	}
}

func TestListScenesFields(t *testing.T) {
	fs := &fixtureServer{}
	ts := newServer(t, map[string]string{"/JayneCobb#1": "jayne.html"}, fs)
	ch, err := testScraper(ts).ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(t, ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	if got := fs.requests(); len(got) != 1 || !strings.Contains(got[0], "order_by=newest") {
		t.Errorf("requests = %v", got)
	}
	sc := scenes[0]
	if sc.ID != "67725" || sc.SiteID != siteID || sc.StudioURL != studioURL {
		t.Errorf("identity = %q/%q/%q", sc.ID, sc.SiteID, sc.StudioURL)
	}
	if sc.Title != "Ass Obsession Facesit \u2013 Hot MILF Winks, Spreads & Takes Your Cum" {
		t.Errorf("title = %q", sc.Title)
	}
	if !strings.HasSuffix(sc.URL, "/clips/67725-ass-obsession-facesit-hot-milf-winks-spreads-takes-your-cum") {
		t.Errorf("url = %q", sc.URL)
	}
	if sc.Date.Format("2006-01-02T15:04:05") != "2026-12-11T15:00:11" {
		t.Errorf("date = %v", sc.Date)
	}
	if !strings.Contains(sc.Description, "ass obsession") || !strings.Contains(sc.Description, "\n") {
		t.Errorf("description = %q", sc.Description)
	}
	if sc.Duration != 695 || sc.Resolution != "1440x1080" || sc.Width != 1440 || sc.Height != 1080 || sc.Format != "1080p" {
		t.Errorf("technical = %d %q %dx%d %q", sc.Duration, sc.Resolution, sc.Width, sc.Height, sc.Format)
	}
	if sc.Studio != "Jayne Cobb" || len(sc.Performers) != 1 || sc.Performers[0] != "Jayne Cobb" {
		t.Errorf("studio/performers = %q %v", sc.Studio, sc.Performers)
	}
	if strings.Join(sc.Categories, "|") != "Face Sitting|Ass Eating|Asshole Fetish" {
		t.Errorf("categories = %v", sc.Categories)
	}
	if len(sc.Tags) != 6 || sc.Tags[0] != "MILF" {
		t.Errorf("tags = %v", sc.Tags)
	}
	if !strings.HasSuffix(sc.Thumbnail, "/cover/lg.webp") || !strings.HasSuffix(sc.Preview, "/preview/trailer.mp4") {
		t.Errorf("media = %q %q", sc.Thumbnail, sc.Preview)
	}
	if len(sc.PriceHistory) != 1 || sc.PriceHistory[0].Regular != 14.98 || sc.PriceHistory[0].Currency != "USD" || sc.PriceHistory[0].IsOnSale {
		t.Errorf("price = %+v", sc.PriceHistory)
	}
}

func TestPagination(t *testing.T) {
	fs := &fixtureServer{}
	ts := newServer(t, map[string]string{"/BaalEldritch#1": "baal_p1.html", "/BaalEldritch#2": "baal_p2.html"}, fs)
	ch, err := testScraper(ts).ListScenes(context.Background(), "https://www.clips.com/BaalEldritch", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(t, ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 4 {
		t.Fatalf("got %d scenes, want 4", len(scenes))
	}
	if got := fs.requests(); len(got) != 2 || !strings.Contains(got[1], "page=2") {
		t.Errorf("requests = %v, want exactly pages 1 and 2", got)
	}
}

func TestCategoryFilterIsForwarded(t *testing.T) {
	fs := &fixtureServer{}
	ts := newServer(t, map[string]string{"/JayneCobb#1": "jayne.html"}, fs)
	ch, err := testScraper(ts).ListScenes(context.Background(), studioURL+"?categories=cuckold", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	collect(t, ch)
	if got := fs.requests(); len(got) != 1 || !strings.Contains(got[0], "categories=cuckold") {
		t.Errorf("requests = %v", got)
	}
}

func TestUnknownStoreIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(fixture(t, "notfound.html"))
	}))
	defer ts.Close()
	ch, err := testScraper(ts).ListScenes(context.Background(), "https://www.clips.com/zzznotastore", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(t, ch)
	if len(scenes) != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "no such store") {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("class = %v, want parse failure", scraper.Classify(errs[0]))
	}
}

func TestKnownRoundTrip(t *testing.T) {
	ts := newServer(t, map[string]string{"/BaalEldritch#1": "baal_p1.html", "/BaalEldritch#2": "baal_p2.html"}, &fixtureServer{})
	s := testScraper(ts)
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "https://www.clips.com/BaalEldritch", o)
	}, scraper.ListOpts{})
}

func TestCancellable(t *testing.T) {
	ts := newServer(t, map[string]string{"/JayneCobb#1": "jayne.html"}, &fixtureServer{})
	testutil.AssertCancellable(t, testScraper(ts), studioURL, scraper.ListOpts{})
}

func TestFixtureIsRawCapture(t *testing.T) {
	b := string(fixture(t, "jayne.html"))
	for _, want := range []string{`\"pricing\":{\"price\":14.98`, `\u0026`, `\"published_at\":\"2026-12-11T15:00:11+00:00\"`} {
		if !strings.Contains(b, want) {
			t.Errorf("fixture lost raw form %q", want)
		}
	}
}

func TestToSceneDiscountAndBadDate(t *testing.T) {
	var c clip
	if err := json.Unmarshal([]byte(`{"id":7,"slug":"x","title":"X","purchasable":true,"published_at":"yesterday",
		"pricing":{"price":20,"discount_price":15,"has_discount":true,"currency":"USD"}}`), &c); err != nil {
		t.Fatal(err)
	}
	sc := New().toScene("https://www.clips.com/S", c, time.Now().UTC())
	if !sc.Date.IsZero() {
		t.Errorf("date = %v, want zero", sc.Date)
	}
	if len(sc.PriceHistory) != 1 {
		t.Fatalf("price history = %+v", sc.PriceHistory)
	}
	p := sc.PriceHistory[0]
	if !p.IsOnSale || p.Discounted != 15 || p.DiscountPercent != 25 {
		t.Errorf("price = %+v, want on sale at 15, 25%% off", p)
	}
}

func TestPreferredStudioURL(t *testing.T) {
	s := New()
	for in, want := range map[string]string{
		"https://www.clips.com/JayneCobb":                "https://www.clips.com/jaynecobb",
		"http://clips.com/jaynecobb/":                    "https://www.clips.com/jaynecobb",
		"https://clips.com/JayneCobb?categories=cuckold": "https://www.clips.com/jaynecobb?categories=cuckold",
		"https://www.clips.com/stores":                   "",
	} {
		if got := s.PreferredStudioURL(in); got != want {
			t.Errorf("PreferredStudioURL(%q) = %q, want %q", in, got, want)
		}
	}
}
