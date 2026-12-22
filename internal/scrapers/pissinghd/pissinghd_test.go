package pissinghd

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

var _ scraper.StudioScraper = (*Scraper)(nil)

func card(base, id, title, dur string) string {
	return fmt.Sprintf(`<a class="card" href="%s/view/%s/slug-%s">
  <div class="thumb">
    <img src="https://cdn.example.com/%s.jpg" alt="x" loading="lazy">
    <div class="badges">
      <span class="badge"><svg class="icon" viewBox="0 0 24 24"><path d="M1"/></svg> 57</span>
      <span class="badge">%s</span>
    </div>
  </div>
  <h3>%s</h3>
</a>`, base, id, id, id, dur, title)
}

func listing(pages int, cards ...string) string {
	return fmt.Sprintf(`<main class="wrap"><div class="section-head"><h1>Latest Videos</h1><span class="count">30 total · page 1 of %d</span></div><div class="grid">%s</div></main>`,
		pages, strings.Join(cards, ""))
}

const detailPage = `<article><h1>T</h1><div class="desc"><p>Line one<br />line &amp; two.</p></div></article>`

func TestParseListingPage(t *testing.T) {
	items := parseListingPage([]byte(listing(2,
		card("https://t.example", "30965", "First &amp; Scene", "29:08"),
		card("https://t.example", "30966", "Second", "1:02:03"))))
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}
	it := items[0]
	if it.id != "30965" || it.title != "First & Scene" || it.duration != 29*60+8 {
		t.Errorf("item = %+v", it)
	}
	if it.url != "https://t.example/view/30965/slug-30965" || it.thumbnail != "https://cdn.example.com/30965.jpg" {
		t.Errorf("item = %+v", it)
	}
	if items[1].duration != 3723 {
		t.Errorf("duration = %d", items[1].duration)
	}
	if got := parsePageCount([]byte(listing(2))); got != 2 {
		t.Errorf("page count = %d", got)
	}
}

func TestParseDescription(t *testing.T) {
	if got := parseDescription([]byte(detailPage)); got != "Line one line & two." {
		t.Errorf("description = %q", got)
	}
}

func server(t *testing.T, onDetail func(path string)) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "2":
			_, _ = fmt.Fprint(w, listing(2, card(base, "31004", "Third", "10:00")))
		case r.URL.Path == "/videos":
			_, _ = fmt.Fprint(w, listing(2,
				card(base, "30965", "First", "29:08"),
				card(base, "30966", "Second", "20:00")))
		case strings.HasPrefix(r.URL.Path, "/view/"):
			if onDetail != nil {
				onDetail(r.URL.Path)
			}
			_, _ = fmt.Fprint(w, detailPage)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts
}

func TestRun(t *testing.T) {
	ts := server(t, nil)
	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Delay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	got := testutil.CollectScenes(t, ch)
	if len(got) != 3 {
		t.Fatalf("got %d scenes, want 3", len(got))
	}
	if got[0].SiteID != "pissinghd" || got[0].Title != "First" || got[0].Duration != 29*60+8 {
		t.Errorf("scene = %+v", got[0])
	}
	if got[0].Description != "Line one line & two." {
		t.Errorf("description = %q", got[0].Description)
	}
	if got[0].URL != ts.URL+"/view/30965/slug-30965" {
		t.Errorf("URL = %q", got[0].URL)
	}
}

// Known scenes are skipped without ending the walk, so a new scene on a later
// page is still found, and their detail pages are not fetched.
func TestKnownIDsSkipDetailAndKeepWalking(t *testing.T) {
	var fetched []string
	ts := server(t, func(p string) { fetched = append(fetched, p) })
	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{
		KnownIDs: map[string]bool{"30966": true},
		Delay:    time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := testutil.CollectScenes(t, ch)
	if len(got) != 2 || got[1].ID != "31004" {
		t.Fatalf("got %+v", got)
	}
	for _, p := range fetched {
		if strings.Contains(p, "30966") {
			t.Errorf("known scene detail fetched: %s", p)
		}
	}
}

func TestEmptyListingIsParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}
	ch, _ := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{})
	var errs, scenes int
	for r := range ch {
		switch r.Kind {
		case scraper.KindError:
			errs++
		case scraper.KindScene:
			scenes++
		}
	}
	if errs != 1 || scenes != 0 {
		t.Errorf("errors=%d scenes=%d, want 1 and 0", errs, scenes)
	}
}

func TestKnownRoundTripSkipsDetail(t *testing.T) {
	var mu sync.Mutex
	var fetched []string
	ts := server(t, func(p string) {
		mu.Lock()
		fetched = append(fetched, p)
		mu.Unlock()
	})
	s := &Scraper{client: ts.Client()}
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), ts.URL, o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{Delay: time.Millisecond})

	mu.Lock()
	fetched = nil
	mu.Unlock()
	known := map[scraper.SceneKey]bool{{SiteID: first[0].SiteID, ID: first[0].ID}: true}
	ch, err := run(scraper.ListOpts{Delay: time.Millisecond, KnownScenes: known})
	if err != nil {
		t.Fatal(err)
	}
	testutil.CollectScenes(t, ch)
	mu.Lock()
	defer mu.Unlock()
	if len(fetched) != len(first)-1 {
		t.Errorf("detail requests = %v, want %d", fetched, len(first)-1)
	}
	for _, p := range fetched {
		if strings.Contains(p, "/"+first[0].ID+"/") {
			t.Errorf("known scene detail fetched: %s", p)
		}
	}
}

func TestFailedDetailIsReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/videos":
			_, _ = fmt.Fprint(w, listing(1,
				card(base, "1", "Titled", "10:00"),
				card(base, "2", "", "10:00"),
				card(base, "3", "Fine", "10:00")))
		case "/view/1/slug-1", "/view/2/slug-2":
			http.NotFound(w, r)
		default:
			_, _ = fmt.Fprint(w, detailPage)
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]bool{} // ID -> DetailMissing
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			byID[r.Scene.ID] = r.Scene.DetailMissing
			if r.Err != nil {
				errs = append(errs, r.Err)
			}
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 2 {
		t.Errorf("errors = %v, want 2 (titled and untitled failures)", errs)
	}
	if len(byID) != 2 || !byID["1"] || byID["3"] {
		t.Errorf("scenes (ID -> DetailMissing) = %v, want 1 marked, 3 intact, 2 absent", byID)
	}
}
