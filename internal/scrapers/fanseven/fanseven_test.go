package fanseven

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const studioURL = "https://fanseven.com/en/creator/dirtytina"

func TestMatchesURL(t *testing.T) {
	s := New()
	for u, want := range map[string]bool{
		"https://fanseven.com/en/creator/dirtytina":      true,
		"https://fanseven.com/de/creator/dirtytina/":     true,
		"https://www.fanseven.com/creator/dirtytina":     true,
		"https://fanseven.com/en/creator/dirtytina?x=1":  true,
		"https://fanseven.com":                           false,
		"https://fanseven.com/en/creators":               false,
		"https://fanseven.com/en/creators/alle":          false,
		"https://fanseven.com/en/content/some-slug":      false,
		"https://fanseven.com/en/creator/dirtytina/more": false,
		"https://notfanseven.com/en/creator/dirtytina":   false,
	} {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestPreferredStudioURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://fanseven.com/de/creator/DirtyTina",
		"https://www.fanseven.com/creator/dirtytina/",
		studioURL,
	} {
		if got := s.PreferredStudioURL(u); got != studioURL {
			t.Errorf("PreferredStudioURL(%q) = %q", u, got)
		}
	}
}

type fixtureServer struct {
	mu        sync.Mutex
	languages []string
	creators  []string
}

// newServer pages the fixture by limit/offset as the API does.
func newServer(t *testing.T, items []json.RawMessage, total int, fs *fixtureServer) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/content" {
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("mediaFormat") != "video" {
			t.Errorf("mediaFormat = %q, want video", q.Get("mediaFormat"))
		}
		fs.mu.Lock()
		fs.languages = append(fs.languages, r.Header.Get("Accept-Language"))
		fs.creators = append(fs.creators, q.Get("creator"))
		fs.mu.Unlock()
		limit, _ := strconv.Atoi(q.Get("limit"))
		offset, _ := strconv.Atoi(q.Get("offset"))
		end := min(offset+limit, len(items))
		page := []json.RawMessage{}
		if offset < len(items) {
			page = items[offset:end]
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"items": page, "total": total})
	}))
	t.Cleanup(ts.Close)
	return ts
}

func loadFixture(t *testing.T) []json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("testdata/videos.json")
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Items
}

func testScraper(ts *httptest.Server, pageSize int) *Scraper {
	s := New()
	s.Client = ts.Client()
	s.apiBase = ts.URL
	s.pageSize = pageSize
	return s
}

func collect(t *testing.T, ch <-chan scraper.SceneResult) ([]models.Scene, []error) {
	t.Helper()
	var scenes []models.Scene
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	return scenes, errs
}

func TestListScenes(t *testing.T) {
	items := loadFixture(t)
	fs := &fixtureServer{}
	ts := newServer(t, items, len(items), fs)
	s := testScraper(ts, 2)

	ch, err := s.ListScenes(context.Background(), "https://fanseven.com/de/creator/DirtyTina", scraper.ListOpts{})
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
	if len(fs.creators) != 2 {
		t.Errorf("requests = %d, want 2 (page size 2, 3 items)", len(fs.creators))
	}
	for i, c := range fs.creators {
		if c != "dirtytina" {
			t.Errorf("request %d creator = %q, want lowercased handle", i, c)
		}
		if fs.languages[i] != "en" {
			t.Errorf("request %d Accept-Language = %q, want en", i, fs.languages[i])
		}
	}

	ppv := scenes[0]
	if ppv.ID != "281ab4fd-d481-4cfc-8f75-b6087db69795" || ppv.SiteID != siteID {
		t.Errorf("ID/SiteID = %q/%q", ppv.ID, ppv.SiteID)
	}
	if ppv.URL != "https://fanseven.com/en/content/massier-auch-meine-fotze-mobiler-massage-service" {
		t.Errorf("URL = %q", ppv.URL)
	}
	if ppv.Title == "" || ppv.Description == "" {
		t.Error("title or description empty")
	}
	if want := time.Date(2026, 12, 13, 8, 0, 2, 578000000, time.UTC); !ppv.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", ppv.Date, want)
	}
	if ppv.Duration != 969 {
		t.Errorf("Duration = %d", ppv.Duration)
	}
	if ppv.Studio != "DirtyTina" || len(ppv.Performers) != 1 || ppv.Performers[0] != "DirtyTina" {
		t.Errorf("Studio/Performers = %q/%v", ppv.Studio, ppv.Performers)
	}
	if len(ppv.Tags) == 0 {
		t.Error("no tags")
	}
	if ppv.Thumbnail == "" || ppv.Thumbnail[:len("https://fanseven.com/imgproxy/")] != "https://fanseven.com/imgproxy/" {
		t.Errorf("Thumbnail = %q", ppv.Thumbnail)
	}
	if len(ppv.PriceHistory) != 1 || ppv.PriceHistory[0].Regular != 15 || ppv.PriceHistory[0].Currency != "EUR" || ppv.PriceHistory[0].IsFree {
		t.Errorf("PriceHistory = %+v", ppv.PriceHistory)
	}

	if scenes[1].Duration != 0 {
		t.Errorf("missing duration should stay 0, got %d", scenes[1].Duration)
	}
	feed := scenes[2]
	if len(feed.PriceHistory) != 0 {
		t.Errorf("feed post must not be priced: %+v", feed.PriceHistory)
	}
}

func TestListScenesRequestsLanguage(t *testing.T) {
	items := loadFixture(t)
	fs := &fixtureServer{}
	ts := newServer(t, items, len(items), fs)
	s := testScraper(ts, 10)
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{Language: "de"})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(t, ch)
	if len(errs) != 0 || len(scenes) != 3 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if fs.languages[0] != "de" {
		t.Errorf("Accept-Language = %q, want de", fs.languages[0])
	}
	if scenes[0].URL != "https://fanseven.com/de/content/massier-auch-meine-fotze-mobiler-massage-service" {
		t.Errorf("URL = %q", scenes[0].URL)
	}
}

func TestForeignItemIsAParseError(t *testing.T) {
	items := loadFixture(t)
	var other map[string]any
	if err := json.Unmarshal(items[0], &other); err != nil {
		t.Fatal(err)
	}
	other["creator"] = map[string]any{"handle": "someoneelse", "displayName": "X"}
	b, _ := json.Marshal(other)
	ts := newServer(t, []json.RawMessage{items[1], b}, 51816, &fixtureServer{})
	s := testScraper(ts, 10)
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(t, ch)
	if len(scenes) != 0 {
		t.Errorf("emitted %d scenes from an unfiltered listing", len(scenes))
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one ParseError", errs)
	}
}

func TestKnownRoundTrip(t *testing.T) {
	items := loadFixture(t)
	ts := newServer(t, items, len(items), &fixtureServer{})
	s := testScraper(ts, 2)
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), studioURL, o)
	}, scraper.ListOpts{})
}

func TestCancellable(t *testing.T) {
	items := loadFixture(t)
	ts := newServer(t, items, len(items), &fixtureServer{})
	testutil.AssertCancellable(t, testScraper(ts, 1), studioURL, scraper.ListOpts{})
}

func TestLanguagesAreNormalizedTags(t *testing.T) {
	langs := New().Languages()
	if len(langs) == 0 || langs[0] != "en" {
		t.Fatalf("Languages() = %v, want en first", langs)
	}
	for _, l := range langs {
		if tag, err := scraper.NormalizeLanguage(l); err != nil || tag != l {
			t.Errorf("Languages() entry %q is not a normalized tag", l)
		}
	}
}
