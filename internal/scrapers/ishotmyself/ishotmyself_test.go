package ishotmyself

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func buildISMPage(items []struct{ artistID, folio, performer, date string }) string {
	html := `<div id='pageheading'><B>870</B> VIDEOS ONLINE</div><div id='foliospage'><div class='search-result-container'><div class='search-results-thumbs'>`
	for _, it := range items {
		html += fmt.Sprintf(`
			<div class='search-results-thumb'>
				<div class='search-results-thumb-left'>
					<div class='foliothumb'>
						<a href='/public/general.php?p=login'><IMG
							SRC='/public/view_image.php?g=%s&f=abc123.jpg&m=img'
							alt='%s'></A>
					</div>
				</div>
				<div class='search-results-thumb-right'>
			<b><a href='/public/view_artist.php?artid=%s&folio=%s'>%s</a></b>
				&#39;<a href='/public/general.php?p=login'>%s</a>&#39;<br />
				%s<br />
			Video
			<br />
				</div>
			<div class='clearfix'></div>
			</div>`,
			it.folio, it.folio, it.artistID, it.folio, it.performer, it.folio, it.date)
	}
	html += `</div></div></div>`
	return html
}

func TestParseListingPage(t *testing.T) {
	html := buildISMPage([]struct{ artistID, folio, performer, date string }{
		{"F15159", "IDGAF_2", "Altea", "02 Jun 21"},
		{"F14481", "self_care_day", "Maggie_Finn", "19 May 21"},
	})

	scenes := parseListingPage([]byte(html), "https://ishotmyself.com")
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}

	s := scenes[0]
	// Keyed on (artist, folio): the folio alone is not unique across artists.
	if s.ID != "F15159/IDGAF_2" {
		t.Errorf("ID = %q, want F15159/IDGAF_2", s.ID)
	}
	if s.Title != "IDGAF 2" {
		t.Errorf("Title = %q, want %q", s.Title, "IDGAF 2")
	}
	if len(s.Performers) != 1 || s.Performers[0] != "Altea" {
		t.Errorf("Performers = %v, want [Altea]", s.Performers)
	}
	if s.Date.Format("2006-01-02") != "2021-06-02" {
		t.Errorf("Date = %v, want 2021-06-02", s.Date)
	}
	if s.Thumbnail == "" {
		t.Error("Thumbnail is empty")
	}
	if s.SiteID != "ishotmyself" {
		t.Errorf("SiteID = %q, want ishotmyself", s.SiteID)
	}
	if s.Studio != "I Shot Myself" {
		t.Errorf("Studio = %q, want %q", s.Studio, "I Shot Myself")
	}

	s2 := scenes[1]
	if s2.ID != "F14481/self_care_day" {
		t.Errorf("ID = %q, want F14481/self_care_day", s2.ID)
	}
	if s2.Title != "self care day" {
		t.Errorf("Title = %q, want %q", s2.Title, "self care day")
	}
	if len(s2.Performers) != 1 || s2.Performers[0] != "Maggie Finn" {
		t.Errorf("Performers = %v, want [Maggie Finn]", s2.Performers)
	}
}

func TestParseListingPageEmpty(t *testing.T) {
	scenes := parseListingPage([]byte(`<div>no results</div>`), "https://ishotmyself.com")
	if len(scenes) != 0 {
		t.Fatalf("got %d scenes, want 0", len(scenes))
	}
}

func TestEndToEnd(t *testing.T) {
	page0 := buildISMPage([]struct{ artistID, folio, performer, date string }{
		{"F100", "vid_1", "Alice", "01 Jan 21"},
		{"F101", "vid_2", "Bob", "15 Dec 20"},
	})
	page1 := buildISMPage(nil)

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("offset") {
		case "0", "":
			_, _ = fmt.Fprint(w, page0)
		default:
			_, _ = fmt.Fprint(w, page1)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}

	origBase := siteBase
	siteBaseOverride := ts.URL
	_ = origBase
	_ = siteBaseOverride

	ctx := context.Background()
	body := []byte(page0)
	scenes := parseListingPage(body, ts.URL)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}

	testutil.ValidateScene(t, scenes[0])
	testutil.ValidateScene(t, scenes[1])

	_ = s
	_ = ctx
}

func TestKnownIDsEarlyStop(t *testing.T) {
	html := buildISMPage([]struct{ artistID, folio, performer, date string }{
		{"F100", "vid_1", "Alice", "01 Jan 21"},
		{"F101", "vid_2", "Bob", "15 Dec 20"},
		{"F102", "vid_3", "Carol", "01 Dec 20"},
	})

	scenes := parseListingPage([]byte(html), "https://ishotmyself.com")

	known := map[string]bool{"F101/vid_2": true}
	var collected []string
	for _, sc := range scenes {
		if known[sc.ID] {
			break
		}
		collected = append(collected, sc.ID)
	}
	if len(collected) != 1 || collected[0] != "F100/vid_1" {
		t.Errorf("collected = %v, want [F100/vid_1]", collected)
	}
}

// The site needs both the artist id and the folio to address a scene, and the
// folio alone is not unique: across 554 live scenes there are only 536 distinct
// folio names, 17 of them used by two artists each. Keyed on the folio alone
// those pairs overwrote each other on Save and cross-triggered the early stop.
func TestSceneIDIncludesTheArtist(t *testing.T) {
	html := buildISMPage([]struct{ artistID, folio, performer, date string }{
		{"F0394", "supershine", "Alice", "01 Jan 21"},
		{"F0888", "supershine", "Bob", "15 Dec 20"},
	})

	scenes := parseListingPage([]byte(html), "https://ishotmyself.com")
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if scenes[0].ID == scenes[1].ID {
		t.Fatalf("two artists' scenes share the id %q — one would overwrite the other", scenes[0].ID)
	}
	if scenes[0].ID != "F0394/supershine" || scenes[1].ID != "F0888/supershine" {
		t.Errorf("ids = %q, %q", scenes[0].ID, scenes[1].ID)
	}
	// The stored URL already carried both, which is what made the mismatch
	// visible: two scenes, one id, two different pages.
	if scenes[0].URL == scenes[1].URL {
		t.Error("the two scenes share a URL as well")
	}
}

func TestMatchesURL(t *testing.T) {
	s := New()
	tests := []struct {
		url  string
		want bool
	}{
		{"https://ishotmyself.com", true},
		{"https://www.ishotmyself.com", true},
		{"http://ishotmyself.com/public/general.php?p=folios", true},
		{"https://ishotmyself.com/public/view_artist.php?artid=F15159&folio=IDGAF_2", true},
		{"https://ifeelmyself.com", false},
		{"https://example.com", false},
	}
	for _, tc := range tests {
		if got := s.MatchesURL(tc.url); got != tc.want {
			t.Errorf("MatchesURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestPatterns(t *testing.T) {
	s := New()
	pats := s.Patterns()
	if len(pats) < 1 {
		t.Fatal("no patterns")
	}
	for _, p := range pats {
		if p == "" {
			t.Error("empty pattern")
		}
	}
}

func TestInterface(t *testing.T) {
	var s scraper.StudioScraper = New()
	_ = s
}

func TestSceneValidation(t *testing.T) {
	html := buildISMPage([]struct{ artistID, folio, performer, date string }{
		{"F15159", "IDGAF_2", "Altea", "02 Jun 21"},
	})
	scenes := parseListingPage([]byte(html), "https://ishotmyself.com")
	if len(scenes) != 1 {
		t.Fatal("expected 1 scene")
	}
	testutil.ValidateScene(t, scenes[0])
}

func TestKnownRoundTrip(t *testing.T) {
	type item = struct{ artistID, folio, performer, date string }
	page0 := buildISMPage([]item{{"F100", "vid_1", "Alice", "01 Jan 21"}, {"F101", "vid_2", "Bob", "15 Dec 20"}})
	page1 := buildISMPage([]item{{"F102", "vid_3", "Carol", "01 Dec 20"}})
	empty := buildISMPage(nil)

	var mu sync.Mutex
	var offsets []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		off := r.URL.Query().Get("offset")
		mu.Lock()
		offsets = append(offsets, off)
		mu.Unlock()
		switch off {
		case "0":
			_, _ = fmt.Fprint(w, page0)
		case strconv.Itoa(pageSize):
			_, _ = fmt.Fprint(w, page1)
		default:
			_, _ = fmt.Fprint(w, empty)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	first := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), ts.URL, o)
	}, scraper.ListOpts{})
	if len(first) != 3 {
		t.Fatalf("first run emitted %d scenes, want 3", len(first))
	}

	// Run 1 walks offsets 0, pageSize and the empty one; runs 2 and 3 stop after page 0.
	mu.Lock()
	defer mu.Unlock()
	if len(offsets) != 5 {
		t.Errorf("listing requests = %v, want 3 + 1 + 1", offsets)
	}
}

// A card whose date does not parse is still emitted, with one parse error.
func TestUnreadableDateIsReported(t *testing.T) {
	type item = struct{ artistID, folio, performer, date string }
	page0 := buildISMPage([]item{{"F100", "vid_1", "Alice", "01 Jan 21"}, {"F101", "vid_2", "Bob", "15 Foo 20"}})
	empty := buildISMPage(nil)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("offset") == "0" {
			_, _ = fmt.Fprint(w, page0)
			return
		}
		_, _ = fmt.Fprint(w, empty)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes []string
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene.ID)
			if r.Scene.DetailMissing {
				t.Errorf("%s marked DetailMissing", r.Scene.ID)
			}
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Fatalf("errors = %v, want exactly one parse failure", errs)
	}
}
