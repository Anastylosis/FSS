package girlsgonewild

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://girlsgonewild.com/",
		"https://girlsgonewild.com",
		"https://girlsgonewild.com/new-videos",
		"https://girlsgonewild.com/new-videos/2",
		"https://girlsgonewild.com/studios/firstanalteens_studio",
		"https://girlsgonewild.com/model/5251/olivia_westsun",
		"https://girlsgonewild.com/genre/anal",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("no match: %s", u)
		}
	}
	for _, u := range []string{"https://girlsgonewild.com/watch/1/x", "https://example.com/"} {
		if s.MatchesURL(u) {
			t.Errorf("unexpected match: %s", u)
		}
	}
}

func TestListPath(t *testing.T) {
	for u, want := range map[string]string{
		"https://girlsgonewild.com/":                  "/new-videos",
		"https://girlsgonewild.com/studios/x_studio":  "/studios/x_studio",
		"https://girlsgonewild.com/model/5251/olivia": "/model/5251/olivia",
		"https://girlsgonewild.com/genre/anal":        "/genre/anal",
		"https://girlsgonewild.com/new-videos/7":      "/new-videos",
	} {
		if got := listPath(u); got != want {
			t.Errorf("listPath(%s) = %q, want %q", u, got, want)
		}
	}
}

func TestParseCardsAndLastPage(t *testing.T) {
	page := read(t, "list.html")
	cards := parseCards(page)
	if len(cards) != 3 {
		t.Fatalf("cards = %d", len(cards))
	}
	c := cards[0]
	if c.id != "5540062" || c.duration != 24*60 || !c.date.Equal(time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)) ||
		!strings.Contains(c.url, "/watch/5540062/") || c.title == "" || !strings.HasPrefix(c.thumb, "https://") {
		t.Errorf("card = %+v", c)
	}
	if n := lastPage(page, "/new-videos"); n != 903 {
		t.Errorf("lastPage = %d", n)
	}
	if n := lastPage("<html></html>", "/studios/x"); n != 1 {
		t.Errorf("lastPage without pagination = %d", n)
	}
}

func TestCardDuration(t *testing.T) {
	if cardDuration("1 h 5 min") != 3900 || cardDuration("24 min") != 1440 {
		t.Error("cardDuration")
	}
}

func TestToScene(t *testing.T) {
	c := parseCards(read(t, "list.html"))[0]
	sc := toScene(c, read(t, "detail.html"), "https://girlsgonewild.com/new-videos", time.Now())
	if len(sc.Performers) != 1 || sc.Performers[0] != "Olivia Westsun" || sc.Studio != "firstanalteens Studio" {
		t.Errorf("Performers/Studio = %v / %q", sc.Performers, sc.Studio)
	}
	if sc.Duration != 24*60+40 || len(sc.Tags) < 10 || sc.Description == "" || sc.Tags[0] != "skinny" {
		t.Errorf("Duration/Tags/Description = %d %v %q", sc.Duration, sc.Tags, sc.Description)
	}
}

func TestListScenesStopsAtKnownAndSkipsItsDetail(t *testing.T) {
	var details atomic.Int32
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/new-videos":
			_, _ = w.Write([]byte(strings.ReplaceAll(read(t, "list.html"), "https://girlsgonewild.com", srv.URL)))
		case strings.HasPrefix(r.URL.Path, "/watch/"):
			details.Add(1)
			_, _ = w.Write([]byte(read(t, "detail.html")))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	// A known ID ends the walk after the page in hand, so page 2 (a 404 here)
	// is never requested.
	ch, err := New().ListScenes(context.Background(), "https://girlsgonewild.com/new-videos", scraper.ListOpts{KnownIDs: map[string]bool{"5554936": true}})
	if err != nil {
		t.Fatal(err)
	}
	n, errs := 0, 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			n++
		case scraper.KindError:
			errs++
		}
	}
	if n != 2 || details.Load() != 2 || errs != 0 {
		t.Errorf("scenes = %d, detail fetches = %d, errors = %d", n, details.Load(), errs)
	}
}

func TestKnownScenesRoundTripSkipsDetail(t *testing.T) {
	var mu sync.Mutex
	details := map[string]int{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/new-videos":
			_, _ = w.Write([]byte(strings.ReplaceAll(read(t, "list.html"), "https://girlsgonewild.com", srv.URL)))
		case r.URL.Path == "/new-videos/2":
			page2 := strings.NewReplacer(`data-content="55`, `data-content="99`, `/watch/55`, `/watch/99`).Replace(read(t, "list.html"))
			_, _ = w.Write([]byte(strings.ReplaceAll(page2, "https://girlsgonewild.com", srv.URL)))
		case strings.HasPrefix(r.URL.Path, "/watch/"):
			mu.Lock()
			details[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write([]byte(read(t, "detail.html")))
		default:
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	s := New()
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return s.ListScenes(context.Background(), srv.URL+"/new-videos", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 6 {
		t.Fatalf("first run emitted %d scenes, want 6", len(first))
	}

	// The last run knew first[0]: its detail page must not have been requested.
	mu.Lock()
	defer mu.Unlock()
	if details[strings.TrimPrefix(first[0].URL, srv.URL)] != 0 {
		t.Errorf("detail requested for known scene %s: %v", first[0].ID, details)
	}
	if len(details) != 2 {
		t.Errorf("one known: %d detail requests, want the other 2 on its page", len(details))
	}
}

func TestUnreadableDateIsReportedOnce(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/new-videos":
			list := strings.Replace(read(t, "list.html"), `label--time">2026-11-20<`, `label--time">2026-13-45<`, 1)
			_, _ = w.Write([]byte(strings.ReplaceAll(list, "https://girlsgonewild.com", srv.URL)))
		case strings.HasPrefix(r.URL.Path, "/watch/5540062"):
			_, _ = w.Write([]byte(strings.Replace(read(t, "detail.html"), "bi-calendar3 me-5\"> 2026-11-20", "bi-calendar3 me-5\"> 2026-13-45", 1)))
		case strings.HasPrefix(r.URL.Path, "/watch/"):
			_, _ = w.Write([]byte(read(t, "detail.html")))
		default:
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	ch, err := New().ListScenes(context.Background(), srv.URL+"/new-videos", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing {
				t.Errorf("scene %s marked DetailMissing", r.Scene.ID)
			}
		case scraper.KindError:
			errs++
			if scraper.Classify(r.Err) != scraper.FailureParse {
				t.Errorf("error %v is not a parse failure", r.Err)
			}
		}
	}
	if scenes != 3 || errs != 1 {
		t.Errorf("scenes = %d, errors = %d, want 3 and 1", scenes, errs)
	}
}

func TestFailedDetailKeepsThePage(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/new-videos":
			_, _ = w.Write([]byte(strings.ReplaceAll(read(t, "list.html"), "https://girlsgonewild.com", srv.URL)))
		case strings.HasPrefix(r.URL.Path, "/watch/5540062"):
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/watch/"):
			_, _ = w.Write([]byte(read(t, "detail.html")))
		default:
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	ch, err := New().ListScenes(context.Background(), srv.URL+"/new-videos", scraper.ListOpts{})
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
				if r.Scene.ID != "5540062" || r.Err == nil || r.Scene.Title == "" {
					t.Errorf("marked scene %+v, err %v", r.Scene, r.Err)
				}
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 3 || marked != 1 || errs != 0 {
		t.Errorf("scenes = %d, marked = %d, separate errors = %d, want 3, 1, 0", scenes, marked, errs)
	}
}
