package femdomempire

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func readFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return string(b)
}

func TestMatchesURL(t *testing.T) {
	s := New()
	good := []string{
		"https://femdomempire.com",
		"https://femdomempire.com/",
		"https://www.femdomempire.com/tour/categories/movies/1/latest/",
		"https://femdomempire.com/tour/trailers/Chastity-Sex-Denial.html",
	}
	for _, u := range good {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false, want true", u)
		}
	}
	bad := []string{
		"https://example.com/femdomempire",
		"https://kink.com/channel/foo",
	}
	for _, u := range bad {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true, want false", u)
		}
	}
}

func TestParseCard(t *testing.T) {
	items := parseListingPage([]byte(readFixture(t, "listing.html")))
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	it := items[0]
	if it.id != "3388" {
		t.Errorf("id = %q, want 3388", it.id)
	}
	if it.path != "/tour/trailers/Chastity-Sex-Denial.html" {
		t.Errorf("path = %q", it.path)
	}
	if it.title != "Chastity Sex Denial" {
		t.Errorf("title = %q", it.title)
	}
	if it.duration != 686 { // 11:26
		t.Errorf("duration = %d, want 686", it.duration)
	}
	if len(it.performers) != 1 || it.performers[0] != "Jill Kassidy" {
		t.Errorf("performers = %v", it.performers)
	}
	if it.date.IsZero() || it.date.Format("2006-01-02") != "2026-06-19" {
		t.Errorf("date = %v, want 2026-06-19", it.date)
	}
	if !strings.Contains(it.thumbnail, "57127-1x.jpg") {
		t.Errorf("thumbnail = %q", it.thumbnail)
	}
}

func TestParseDetailPage(t *testing.T) {
	d := parseDetailPage([]byte(readFixture(t, "detail.html")))
	if d.title != "Chastity Sex Denial" {
		t.Errorf("title = %q", d.title)
	}
	if !strings.Contains(d.description, "safe word") {
		t.Errorf("description = %q", d.description)
	}
	want := []string{"Brat Girls", "Brunette", "Chastity", "Tease and Denial"}
	if len(d.tags) != len(want) {
		t.Fatalf("tags = %v, want %v", d.tags, want)
	}
	for i, w := range want {
		if d.tags[i] != w {
			t.Errorf("tag[%d] = %q, want %q", i, d.tags[i], w)
		}
	}
}

// TestListScenes wires a listing page plus detail page through an httptest
// server, exercising the full pagination + worker-pool + toScene path.
func TestListScenes(t *testing.T) {
	listing := readFixture(t, "listing.html")
	detail := readFixture(t, "detail.html")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/tour/trailers/"):
			_, _ = fmt.Fprint(w, detail)
		case strings.Contains(r.URL.Path, "/tour/categories/movies/1/"):
			_, _ = fmt.Fprint(w, listing)
		default:
			// page 2+ : empty -> Done
			_, _ = fmt.Fprint(w, "<html><body></body></html>")
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/tour/categories/movies/1/latest/", scraper.ListOpts{})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}

	var got int
	var first scraper.SceneResult
	for res := range ch {
		if res.Kind == scraper.KindError {
			t.Fatalf("error result: %v", res.Err)
		}
		if res.Kind == scraper.KindScene {
			if got == 0 {
				first = res
			}
			got++
		}
	}
	if got != 3 {
		t.Fatalf("got %d scenes, want 3", got)
	}

	sc := first.Scene
	if sc.SiteID != "femdomempire" {
		t.Errorf("SiteID = %q", sc.SiteID)
	}
	if sc.Studio != "Femdom Empire" {
		t.Errorf("Studio = %q", sc.Studio)
	}
	if sc.Title != "Chastity Sex Denial" {
		t.Errorf("Title = %q", sc.Title)
	}
	if sc.ID != "3388" {
		t.Errorf("ID = %q", sc.ID)
	}
	if sc.Duration != 686 {
		t.Errorf("Duration = %d", sc.Duration)
	}
	if len(sc.Performers) != 1 || sc.Performers[0] != "Jill Kassidy" {
		t.Errorf("Performers = %v", sc.Performers)
	}
	if !strings.Contains(sc.Description, "safe word") {
		t.Errorf("Description = %q", sc.Description)
	}
	if len(sc.Tags) != 4 {
		t.Errorf("Tags = %v", sc.Tags)
	}
	if sc.Date.Format("2006-01-02") != "2026-06-19" {
		t.Errorf("Date = %v", sc.Date)
	}
}

func TestListScenesKnownIDEarlyStop(t *testing.T) {
	listing := readFixture(t, "listing.html")

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/tour/categories/movies/1/") {
			_, _ = fmt.Fprint(w, listing)
			return
		}
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	known := map[string]bool{"3388": true} // first card
	ch, err := s.ListScenes(context.Background(), ts.URL+"/tour/categories/movies/1/latest/", scraper.ListOpts{KnownIDs: known})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}

	var scenes int
	var stopped bool
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	// The known card is first, but the rest of the page is already fetched
	// and is emitted before the walk stops.
	if scenes == 0 {
		t.Error("the rest of the page must still be emitted")
	}
	if !stopped {
		t.Error("expected StoppedEarly")
	}
}

func TestKnownScenesRoundTripSkipsDetail(t *testing.T) {
	listing := readFixture(t, "listing.html")
	page2 := strings.ReplaceAll(listing, "set-target-", "set-target-9")
	page2 = strings.ReplaceAll(page2, "/tour/trailers/", "/tour/trailers/P2-")
	detail := readFixture(t, "detail.html")

	var mu sync.Mutex
	details := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/tour/trailers/"):
			mu.Lock()
			details[r.URL.Path]++
			mu.Unlock()
			_, _ = fmt.Fprint(w, detail)
		case strings.Contains(r.URL.Path, "/tour/categories/movies/1/"):
			_, _ = fmt.Fprint(w, listing)
		case strings.Contains(r.URL.Path, "/tour/categories/movies/2/"):
			_, _ = fmt.Fprint(w, page2)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return s.ListScenes(context.Background(), ts.URL+"/tour/categories/movies/1/latest/", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 6 {
		t.Fatalf("first run emitted %d scenes, want 6", len(first))
	}

	// The last run knew first[0]: its detail page must not have been requested.
	mu.Lock()
	defer mu.Unlock()
	if details[strings.TrimPrefix(first[0].URL, ts.URL)] != 0 {
		t.Errorf("detail requested for known scene %s: %v", first[0].ID, details)
	}
	if len(details) != 2 {
		t.Errorf("one known: %d detail requests, want the other 2 on its page", len(details))
	}
}

func TestFailedDetailMarksSceneAndReportsOnce(t *testing.T) {
	listing := readFixture(t, "listing.html")
	detail := readFixture(t, "detail.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/Forever-a-Footboy.html"):
			w.WriteHeader(http.StatusNotFound)
		case strings.Contains(r.URL.Path, "/tour/trailers/"):
			_, _ = fmt.Fprint(w, detail)
		case strings.Contains(r.URL.Path, "/tour/categories/movies/1/"):
			_, _ = fmt.Fprint(w, listing)
		default:
			_, _ = fmt.Fprint(w, "<html><body></body></html>")
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/tour/categories/movies/1/latest/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, errs, missing int
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			scenes++
			if r.Scene.DetailMissing {
				missing++
				if r.Err == nil {
					t.Error("marked scene carries no error")
				}
			}
		}
	}
	if scenes != 3 || errs != 1 || missing != 1 {
		t.Errorf("scenes=%d errors=%d marked=%d, want 3, 1, 1", scenes, errs, missing)
	}
}

func TestCardDatePlaceholderIsNotBad(t *testing.T) {
	listing := strings.Replace(readFixture(t, "listing.html"), "June 18, 2026", "Coming soon", 1)
	for _, it := range parseListingPage([]byte(listing)) {
		if it.badDate != "" {
			t.Errorf("item %s badDate = %q, want none", it.id, it.badDate)
		}
	}
}

func TestUnreadableCardDateIsOneParseError(t *testing.T) {
	listing := strings.Replace(readFixture(t, "listing.html"), "June 18, 2026", "next week 25", 1)
	detail := readFixture(t, "detail.html")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/tour/trailers/"):
			_, _ = fmt.Fprint(w, detail)
		case strings.Contains(r.URL.Path, "/tour/categories/movies/1/"):
			_, _ = fmt.Fprint(w, listing)
		default:
			_, _ = fmt.Fprint(w, "<html><body></body></html>")
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/tour/categories/movies/1/latest/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, undated int
	var errs []error
	for r := range ch {
		if r.Err != nil {
			errs = append(errs, r.Err)
		}
		if r.Kind == scraper.KindScene {
			scenes++
			if r.Scene.DetailMissing {
				t.Errorf("scene %s marked DetailMissing", r.Scene.ID)
			}
			if r.Scene.Date.IsZero() {
				undated++
			}
		}
	}
	if scenes != 3 || undated != 1 || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("scenes=%d undated=%d errs=%v, want 3, 1 and one parse failure", scenes, undated, errs)
	}
}
