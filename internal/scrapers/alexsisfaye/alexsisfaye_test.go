package alexsisfaye

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func newTestServer(t *testing.T) *httptest.Server {
	listing, detail := fixture(t, "listing.html"), fixture(t, "detail.html")
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write([]byte(listing))
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			_, _ = w.Write([]byte(detail))
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestParseListing(t *testing.T) {
	cards := parseListing(fixture(t, "listing.html"))
	if len(cards) != 2 {
		t.Fatalf("got %d cards, want 2", len(cards))
	}
	c := cards[0]
	if c.slug != "i-m-your-free-use-booby-bitch" || c.title != "I'm Your Free Use Booby Bitch" {
		t.Errorf("card = %+v", c)
	}
	if got := c.date.Format("2006-01-02"); got != "2026-10-14" {
		t.Errorf("date = %s", got)
	}
	if c.duration != 7*60+34 {
		t.Errorf("duration = %d", c.duration)
	}
	if c.thumb != "/media-public/previews/1465/bigthumb-2117-e69f3c0f00ba2b6b29f6c4928b3ddb24.jpg" {
		t.Errorf("thumb = %q", c.thumb)
	}
	if cards[1].duration != 11*60+24 || cards[1].date.Day() != 11 {
		t.Errorf("second card = %+v", cards[1])
	}
}

func TestListScenes(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	studioURL := "https://alexsisfaye.com/videos"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes []scraper.SceneResult
	for r := range ch {
		switch r.Kind {
		case scraper.KindError:
			t.Fatalf("unexpected error: %v", r.Err)
		case scraper.KindScene:
			scenes = append(scenes, r)
		}
	}
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	sc := scenes[0].Scene
	if sc.ID != "i-m-your-free-use-booby-bitch" || sc.SiteID != siteID || sc.StudioURL != studioURL {
		t.Errorf("identity = %q %q %q", sc.ID, sc.SiteID, sc.StudioURL)
	}
	if sc.URL != ts.URL+"/videos/i-m-your-free-use-booby-bitch" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Title != "I'm Your Free Use Booby Bitch" || sc.Studio != "Alexsis Faye" {
		t.Errorf("title/studio = %q %q", sc.Title, sc.Studio)
	}
	if len(sc.Performers) != 1 || sc.Performers[0] != "Alexsis Faye" {
		t.Errorf("performers = %v", sc.Performers)
	}
	if sc.Thumbnail != ts.URL+"/media-public/previews/1465/bigthumb-2117-e69f3c0f00ba2b6b29f6c4928b3ddb24.jpg" {
		t.Errorf("thumbnail = %q", sc.Thumbnail)
	}
	if !strings.HasPrefix(sc.Description, "First I shake this juicy ass") || !strings.Contains(sc.Description, "it's your cock") {
		t.Errorf("description = %q", sc.Description)
	}
	if sc.ScrapedAt.IsZero() {
		t.Error("ScrapedAt unset")
	}
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{"https://alexsisfaye.com", "https://alexsisfaye.com/", "https://www.alexsisfaye.com/videos?page=2"} {
		if !s.MatchesURL(u) {
			t.Errorf("should match %s", u)
		}
	}
	for _, u := range []string{"https://notalexsisfaye.com/", "https://example.com/alexsisfaye.com"} {
		if s.MatchesURL(u) {
			t.Errorf("should not match %s", u)
		}
	}
}

// A stored card must not cost a detail request, and the KnownScenes-only form
// must stop the walk.
func TestKnownScenesSkipDetailRequests(t *testing.T) {
	listing, detail := fixture(t, "listing.html"), fixture(t, "detail.html")
	page2 := strings.NewReplacer(
		"i-m-your-free-use-booby-bitch", "page-two-a",
		"edge-with-me-until-your-brain-goes-fuzzy", "page-two-b",
	).Replace(listing)

	var mu sync.Mutex
	details := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write([]byte(listing))
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "2":
			_, _ = w.Write([]byte(page2))
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			mu.Lock()
			details[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write([]byte(detail))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	first := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "https://alexsisfaye.com/videos", o)
	}, scraper.ListOpts{})

	mu.Lock()
	defer mu.Unlock()
	if got := details["/videos/"+first[0].ID]; got != 1 {
		t.Errorf("detail of the stored scene requested %d times, want 1 (first run only)", got)
	}
}

func TestFailedDetailIsMarkedAndReported(t *testing.T) {
	listing, detail := fixture(t, "listing.html"), fixture(t, "detail.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write([]byte(listing))
		case r.URL.Path == "/videos/i-m-your-free-use-booby-bitch":
			http.Error(w, "boom", http.StatusInternalServerError)
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			_, _ = w.Write([]byte(detail))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), "https://alexsisfaye.com/videos", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, marked, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing {
				marked++
				if r.Err == nil || r.Scene.ID != "i-m-your-free-use-booby-bitch" {
					t.Errorf("marked scene %q without its error (%v)", r.Scene.ID, r.Err)
				}
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes < 2 || marked != 1 || errs != 0 {
		t.Errorf("scenes=%d marked=%d standalone errors=%d, want >=2, 1, 0", scenes, marked, errs)
	}
}

func TestUnreadableDateIsReported(t *testing.T) {
	listing, detail := fixture(t, "listing.html"), fixture(t, "detail.html")
	listing = strings.Replace(listing, "14/10/2026", "31/02/2026", 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write([]byte(listing))
		case strings.HasPrefix(r.URL.Path, "/videos/"):
			_, _ = w.Write([]byte(detail))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), "https://alexsisfaye.com/videos", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, undated, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.Date.IsZero() {
				undated++
			}
			if r.Scene.DetailMissing {
				t.Errorf("scene %q marked DetailMissing", r.Scene.ID)
			}
			if r.Err != nil {
				errs++
				if scraper.Classify(r.Err) != scraper.FailureParse {
					t.Errorf("error class = %v, want parse: %v", scraper.Classify(r.Err), r.Err)
				}
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes < 2 || undated != 1 || errs != 1 {
		t.Errorf("scenes=%d undated=%d errors=%d, want >=2, 1, 1", scenes, undated, errs)
	}
}
