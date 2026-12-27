package hidden

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	studioURL   = "https://hidden.com/ellyclutch"
	performerID = "68151b3fdc01e3001ed5ec46"
)

func TestMatchesURL(t *testing.T) {
	s := New()
	for u, want := range map[string]bool{
		"https://hidden.com/ellyclutch":                          true,
		"https://hidden.com/EllyClutch/":                         true,
		"https://www.hidden.com/ellyclutch?tab=store":            true,
		"https://hidden.com/profile/ellyclutch":                  true,
		"https://hidden.com/some.name_1":                         true,
		"https://hidden.com":                                     false,
		"https://hidden.com/":                                    false,
		"https://hidden.com/explore":                             false,
		"https://hidden.com/messages":                            false,
		"https://hidden.com/profile":                             false,
		"https://hidden.com/favicon.ico":                         false,
		"https://hidden.com/manifest.json":                       false,
		"https://hidden.com/.hidden":                             false,
		"https://hidden.com/_next":                               false,
		"https://hidden.com/ellyclutch/6b1ad703e9e45b58163fde28": false,
		"https://hidden.com/explore/tag/pov":                     false,
		"https://nothidden.com/ellyclutch":                       false,
	} {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestPreferredStudioURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://hidden.com/EllyClutch",
		"https://www.hidden.com/ellyclutch/",
		"https://hidden.com/profile/ellyclutch",
		studioURL,
	} {
		if got := s.PreferredStudioURL(u); got != studioURL {
			t.Errorf("PreferredStudioURL(%q) = %q", u, got)
		}
	}
}

func TestTitleFromCaption(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Who knew our roommate Peter had such a huge dick? 😮💨 One dropped towel later.", "Who knew our roommate Peter had such a huge dick?"},
		{"So my new stepsister... yeah, I used to know him. Then more.", "So my new stepsister... yeah, I used to know him."},
		{"PART 2 🔥 Yeah so after those photos\nsecond line", "PART 2 Yeah so after those photos"},
		{"Josue was hitting DEEP 🤤", "Josue was hitting DEEP"},
		{"🔥🔥\nSecond line wins", "Second line wins"},
		{"", "Scene abc"},
		{"💦", "Scene abc"},
		{strings.Repeat("word ", 30), strings.TrimSpace(strings.Repeat("word ", 16)) + "…"},
	} {
		if got := titleFromCaption(c.in, "abc"); got != c.want {
			t.Errorf("titleFromCaption(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

type fixture struct {
	mu       sync.Mutex
	posts    []json.RawMessage
	profiles map[string]string // username -> display name
	lookups  map[string]int
	queries  []string
}

func loadPosts(t *testing.T) []json.RawMessage {
	t.Helper()
	b, err := os.ReadFile("testdata/store.json")
	if err != nil {
		t.Fatal(err)
	}
	var resp struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(b, &resp); err != nil {
		t.Fatal(err)
	}
	return resp.Data
}

func newFixture(t *testing.T) *fixture {
	return &fixture{
		posts: loadPosts(t),
		profiles: map[string]string{
			"ellyclutch": "Elly Clutch",
			"peterfox":   "peterfox",
			"lucymochi":  " lucymochi",
			"jak":        "Jak Knife",
		},
		lookups: map[string]int{},
	}
}

// server pages the fixture by limit/pageNo as the API does.
func (f *fixture) server(t *testing.T, hits *testutil.RequestCounter) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits != nil {
			hits.Hit()
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.HasPrefix(r.URL.Path, "/api/performers/"):
			name := strings.TrimPrefix(r.URL.Path, "/api/performers/")
			f.mu.Lock()
			f.lookups[name]++
			display, ok := f.profiles[strings.ToLower(name)]
			f.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"status":404,"detail":"Performer profile not available"}`))
				return
			}
			id := "other-" + name
			if strings.EqualFold(name, "ellyclutch") {
				id = performerID
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"status": 0, "data": map[string]any{"_id": id, "name": display, "username": strings.ToLower(name)}})
		case r.URL.Path == "/api/feed/performer/"+performerID:
			q := r.URL.Query()
			f.mu.Lock()
			f.queries = append(f.queries, r.URL.RawQuery)
			f.mu.Unlock()
			if q.Get("contentType") != "store" {
				t.Errorf("contentType = %q, want store", q.Get("contentType"))
			}
			limit, _ := strconv.Atoi(q.Get("limit"))
			page, _ := strconv.Atoi(q.Get("pageNo"))
			start := (page - 1) * limit
			data := []json.RawMessage{}
			if start < len(f.posts) {
				data = f.posts[start:min(start+limit, len(f.posts))]
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "count": len(f.posts), "status": 0})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func testScraper(ts *httptest.Server, pageSize int) *Scraper {
	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	s.pageSize = pageSize
	return s
}

func collect(ch <-chan scraper.SceneResult) ([]models.Scene, []error) {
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
	f := newFixture(t)
	s := testScraper(f.server(t, nil), 2)
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 4 {
		t.Fatalf("got %d scenes, want 4 (the photo set is skipped)", len(scenes))
	}
	if len(f.queries) != 3 {
		t.Errorf("listing requests = %d, want 3 (5 posts, 2 a page)", len(f.queries))
	}
	for name, n := range f.lookups {
		if n != 1 {
			t.Errorf("profile %s looked up %d times, want once", name, n)
		}
	}
	if f.lookups["arikytsya"] != 0 {
		t.Error("looked up a co-performer of a skipped photo set")
	}

	sc := scenes[0]
	if sc.ID != "6b1ad703e9e45b58163fde28" || sc.SiteID != siteID || sc.StudioURL != studioURL {
		t.Errorf("ID/SiteID/StudioURL = %q/%q/%q", sc.ID, sc.SiteID, sc.StudioURL)
	}
	if sc.URL != "https://hidden.com/ellyclutch/6b1ad703e9e45b58163fde28" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Title != "Who knew our roommate Peter had such a huge dick?" {
		t.Errorf("Title = %q", sc.Title)
	}
	if !strings.HasPrefix(sc.Description, "Who knew our roommate Peter") {
		t.Errorf("Description = %q", sc.Description)
	}
	if want := time.Date(2026, 12, 10, 16, 44, 51, 833000000, time.UTC); !sc.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", sc.Date, want)
	}
	if sc.Duration != 1821 {
		t.Errorf("Duration = %d, want the full video's 1821", sc.Duration)
	}
	if sc.Studio != "Elly Clutch" {
		t.Errorf("Studio = %q", sc.Studio)
	}
	if want := []string{"Elly Clutch", "peterfox", "lucymochi"}; strings.Join(sc.Performers, "|") != strings.Join(want, "|") {
		t.Errorf("Performers = %q, want %q", sc.Performers, want)
	}
	if !strings.HasPrefix(sc.Thumbnail, "https://cdn.b.hidden.com/thumbs/") || strings.Contains(sc.Thumbnail, "?") {
		t.Errorf("Thumbnail = %q, want the CDN URL without its expiring token", sc.Thumbnail)
	}
	if len(sc.Tags) != 14 || sc.Tags[0] != "pov" {
		t.Errorf("Tags = %q", sc.Tags)
	}
	if len(sc.Categories) != 1 || sc.Categories[0] != "Threesomes" {
		t.Errorf("Categories = %q", sc.Categories)
	}
	if len(sc.PriceHistory) != 1 || sc.PriceHistory[0].Regular != 29.61 || sc.PriceHistory[0].Currency != "USD" {
		t.Errorf("PriceHistory = %+v", sc.PriceHistory)
	}

	if scenes[1].Performers[1] != "Jak Knife" {
		t.Errorf("co-performer = %q, want the display name", scenes[1].Performers)
	}
	untitled := scenes[2]
	if untitled.Title != "Scene 6988d3319173cbbcaae75cac" || untitled.Description != "" {
		t.Errorf("captionless post: Title %q, Description %q", untitled.Title, untitled.Description)
	}
	if len(scenes[3].Performers) != 1 {
		t.Errorf("solo post Performers = %q", scenes[3].Performers)
	}
}

func TestUnresolvedCoPerformerIsCreditedByUsername(t *testing.T) {
	f := newFixture(t)
	delete(f.profiles, "jak")
	s := testScraper(f.server(t, nil), 10)
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if got := scenes[1].Performers; len(got) != 2 || got[1] != "jak" {
		t.Errorf("Performers = %q, want the username", got)
	}
}

func TestUnknownCreatorIsAnErrorNotAbsent(t *testing.T) {
	f := newFixture(t)
	s := testScraper(f.server(t, nil), 10)
	ch, err := s.ListScenes(context.Background(), "https://hidden.com/nosuchuser", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs := collect(ch)
	if len(scenes) != 0 || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v", len(scenes), errs)
	}
	if !strings.Contains(errs[0].Error(), "no creator profile") {
		t.Errorf("error = %v, want it to name the missing profile", errs[0])
	}
	if scraper.Classify(errs[0]) == scraper.FailureAbsent {
		t.Errorf("unknown creator classified as absent: %v", errs[0])
	}
}

func TestIgnoredFilterIsAParseError(t *testing.T) {
	for name, mutate := range map[string]func(map[string]any){
		"other performer": func(p map[string]any) {
			p["performer"] = map[string]any{"_id": "someoneelse", "name": "X", "username": "x"}
		},
		"feed post": func(p map[string]any) { p["contentType"] = "pay_per_view" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			var p map[string]any
			if err := json.Unmarshal(f.posts[1], &p); err != nil {
				t.Fatal(err)
			}
			mutate(p)
			b, _ := json.Marshal(p)
			f.posts = []json.RawMessage{f.posts[0], b}
			s := testScraper(f.server(t, nil), 10)
			ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
			if err != nil {
				t.Fatal(err)
			}
			scenes, errs := collect(ch)
			if len(scenes) != 0 {
				t.Errorf("emitted %d scenes from an unfiltered listing", len(scenes))
			}
			if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
				t.Errorf("errs = %v, want one ParseError", errs)
			}
		})
	}
}

func TestKnownRoundTrip(t *testing.T) {
	f := newFixture(t)
	s := testScraper(f.server(t, nil), 2)
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), studioURL, o)
	}, scraper.ListOpts{})
}

func TestCancellable(t *testing.T) {
	f := newFixture(t)
	testutil.AssertCancellable(t, testScraper(f.server(t, nil), 1), studioURL, scraper.ListOpts{})
}

// The profile lookup, each co-performer lookup and each page take one slot.
func TestEveryRequestTakesAPacerSlot(t *testing.T) {
	var hits testutil.RequestCounter
	f := newFixture(t)
	s := testScraper(f.server(t, &hits), 10)
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		ch, err := s.ListScenes(ctx, studioURL, scraper.ListOpts{Delay: 150 * time.Millisecond})
		if err != nil {
			t.Fatal(err)
		}
		if errs := testutil.Drain(ch); len(errs) > 0 {
			t.Fatal(errs)
		}
	})
}
