package sensualpain

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	tracks := fixture(t, "tracks.html")
	media := fixture(t, "media.html")
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/tracks.php":
			_, _ = w.Write(tracks)
		case r.URL.Path == "/media.php" && r.URL.Query().Get("id") == "paintoy-casey-cane-ass-caning":
			_, _ = w.Write(media)
		default:
			http.NotFound(w, r)
		}
	}))
}

func collect(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) ([]models.Scene, []scraper.SceneResult) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	var others []scraper.SceneResult
	for r := range ch {
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r.Scene)
		} else {
			others = append(others, r)
		}
	}
	return scenes, others
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://sensualpain.com",
		"https://sensualpain.com/",
		"https://www.sensualpain.com/tracks.php",
		"http://sensualpain.com/media.php?id=x",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("should match %s", u)
		}
	}
	for _, u := range []string{
		"https://notsensualpain.com/",
		"https://sensualpain.com.evil.example/",
		"https://example.com/sensualpain.com",
	} {
		if s.MatchesURL(u) {
			t.Errorf("should not match %s", u)
		}
	}
}

func TestParseListing(t *testing.T) {
	items := parseListing(fixture(t, "tracks.html"))
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	if items[0].id != "0668" || items[0].title != "Paintoy Casey Cane Ass Caning" || items[0].duration != 1213 {
		t.Errorf("item 0 = %+v", items[0])
	}
	if got := items[0].date.Format("2006-01-02"); got != "2026-09-13" {
		t.Errorf("date = %s", got)
	}
	if items[1].duration != 5182 {
		t.Errorf("hour-long duration = %d, want 5182", items[1].duration)
	}
	if items[2].duration != 0 {
		t.Errorf("missing duration = %d, want 0", items[2].duration)
	}
}

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Paintoy Casey Cane Ass Caning": "paintoy-casey-cane-ass-caning",
		"At The Whipping Post - Part 1": "at-the-whipping-post-part-1",
		"  Funnel Fuckery!  ":           "funnel-fuckery",
	}
	for in, want := range cases {
		if got := slugify(in); got != want {
			t.Errorf("slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestListScenes(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.client = ts.Client()

	const studioURL = "https://sensualpain.com"
	scenes, others := collect(t, s, studioURL, scraper.ListOpts{})
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}

	var total int
	for _, r := range others {
		switch r.Kind {
		case scraper.KindTotal:
			total = r.Total
		case scraper.KindError:
			t.Errorf("stray error %v: a failed detail rides on its scene", r.Err)
		}
	}
	if total != 3 {
		t.Errorf("total = %d, want 3", total)
	}
	// The two detail pages that 404 report once each, on their marked scenes.
	if scenes[0].DetailMissing || !scenes[1].DetailMissing || !scenes[2].DetailMissing {
		t.Errorf("DetailMissing = %v %v %v, want false true true",
			scenes[0].DetailMissing, scenes[1].DetailMissing, scenes[2].DetailMissing)
	}

	sc := scenes[0]
	if sc.ID != "0668" || sc.SiteID != "sensualpain" || sc.StudioURL != studioURL || sc.Studio != "Sensual Pain" {
		t.Errorf("identity fields: %+v", sc)
	}
	if sc.Title != "Paintoy Casey Cane Ass Caning" {
		t.Errorf("title = %q", sc.Title)
	}
	if want := ts.URL + "/media.php?id=paintoy-casey-cane-ass-caning"; sc.URL != want {
		t.Errorf("url = %q, want %q", sc.URL, want)
	}
	if sc.Duration != 1213 || sc.Date.Format("2006-01-02") != "2026-09-13" {
		t.Errorf("duration/date = %d / %s", sc.Duration, sc.Date)
	}
	if !strings.HasPrefix(sc.Description, "Thrill seeker Casey") {
		t.Errorf("description = %q", sc.Description)
	}
	if len(sc.Tags) != 6 || sc.Tags[3] != "Casey Cane" {
		t.Errorf("tags = %v", sc.Tags)
	}
	if sc.Thumbnail != "https://sensualpain.com/content/0668_Paintoy_Casey_Cane_Ass_Caning/Main.jpg" {
		t.Errorf("thumbnail = %q", sc.Thumbnail)
	}
	if sc.ScrapedAt.IsZero() {
		t.Error("ScrapedAt unset")
	}

	// A scene whose detail page fails keeps its listing fields.
	if scenes[1].Title != "Four Sessions With Paintoy Eris Mae" || scenes[1].Duration != 5182 || scenes[1].Description != "" {
		t.Errorf("scene 1 = %+v", scenes[1])
	}
}

func TestListScenesKnownIDsStopsEarly(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.client = ts.Client()

	scenes, others := collect(t, s, "https://sensualpain.com", scraper.ListOpts{KnownIDs: map[string]bool{"0667": true}})
	// The stored scene is skipped; the one listed after it is still emitted.
	if len(scenes) != 2 || scenes[0].ID != "0668" || scenes[1].ID != "0664" {
		t.Fatalf("scenes = %+v", scenes)
	}
	stopped := false
	for _, r := range others {
		if r.Kind == scraper.KindStoppedEarly {
			stopped = true
		}
	}
	if !stopped {
		t.Error("expected StoppedEarly")
	}
}

func TestKnownRoundTrip(t *testing.T) {
	tracks := fixture(t, "tracks.html")
	var mu sync.Mutex
	details := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/tracks.php":
			_, _ = w.Write(tracks)
		case "/media.php":
			mu.Lock()
			details[r.URL.Query().Get("id")]++
			mu.Unlock()
			_, _ = w.Write(fixture(t, "media.html"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.client = ts.Client()

	first := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "https://sensualpain.com", o)
	}, scraper.ListOpts{})
	if len(first) != 3 {
		t.Fatalf("first run: %d scenes, want 3", len(first))
	}

	mu.Lock()
	defer mu.Unlock()
	total := 0
	for _, n := range details {
		total += n
	}
	// Run 1 fetches 3 details, run 2 none, run 3 the two that are not known.
	if total != 5 {
		t.Errorf("detail requests = %d (%v), want 5", total, details)
	}
	if n := details[slugify(first[0].Title)]; n != 1 {
		t.Errorf("known scene's detail requested %d times, want 1 (first run only)", n)
	}
}

func TestListScenesNoRecordingsIsParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html></html>"))
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.client = ts.Client()

	scenes, others := collect(t, s, "https://sensualpain.com", scraper.ListOpts{})
	if len(scenes) != 0 || len(others) != 1 || others[0].Kind != scraper.KindError {
		t.Fatalf("scenes=%d others=%+v", len(scenes), others)
	}
	if scraper.Classify(others[0].Err) != scraper.FailureParse {
		t.Errorf("kind = %v, want parse", scraper.Classify(others[0].Err))
	}
}

func TestFailedDetailIsOneMarkedScene(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.client = ts.Client()

	ch, err := s.ListScenes(context.Background(), "https://sensualpain.com", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, marked, errs int
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			scenes++
			if r.Scene.DetailMissing {
				marked++
				if r.Err == nil {
					t.Errorf("marked scene %s carries no error", r.Scene.ID)
				}
			}
		}
	}
	if scenes != 3 || marked != 2 || errs != 2 {
		t.Errorf("scenes=%d marked=%d errs=%d, want 3, 2, 2 (one error per failed detail, none loose)", scenes, marked, errs)
	}
}

func TestUnreadableListingDateIsOneParseError(t *testing.T) {
	ld := func(id, name, date string) string {
		return `<script type="application/ld+json">{"@type":"MusicRecording","name":"` + name + `","url":"https://sensualpain.com/tracks.php#` + id + `","datePublished":"` + date + `"}</script>`
	}
	tracks := ld("1", "Good One", "2026-09-13") + ld("2", "Bad One", "sometime 25") + ld("3", "No Date", "") + ld("4", "Soon", "TBA")
	media := fixture(t, "media.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/tracks.php" {
			_, _ = w.Write([]byte(tracks))
			return
		}
		_, _ = w.Write(media)
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL
	s.client = ts.Client()

	scenes, others := collect(t, s, "https://sensualpain.com", scraper.ListOpts{})
	if len(scenes) != 4 {
		t.Fatalf("got %d scenes, want 4", len(scenes))
	}
	var errs []error
	for _, r := range others {
		if r.Err != nil {
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Fatalf("errors = %v, want one parse failure", errs)
	}
	for _, sc := range scenes {
		if sc.DetailMissing {
			t.Errorf("scene %s marked DetailMissing", sc.ID)
		}
		if sc.ID == "1" && sc.Date.IsZero() {
			t.Error("good date lost")
		}
	}
}
