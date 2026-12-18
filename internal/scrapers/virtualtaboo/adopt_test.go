package virtualtaboo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func testScraper(ts *httptest.Server) *Scraper {
	return &Scraper{cfg: sites[2], client: ts.Client(), baseOverride: ts.URL, matchRe: newMatchRe(sites[2].domain)}
}

func drain(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

// A known first card must not hide the second card of the same page, and its
// detail page is never requested.
func TestKnownFirstCardFinishesPage(t *testing.T) {
	var hot atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/video/hot-vr-scene":
			hot.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, listingHTML)
		}
	}))
	defer ts.Close()

	known := map[scraper.SceneKey]bool{{SiteID: "virtualtaboo", ID: "hot-vr-scene"}: true}
	var ids []string
	stopped := false
	for _, r := range drain(t, testScraper(ts), ts.URL+"/videos", scraper.ListOpts{Workers: 1, KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || ids[0] != "another-scene" || !stopped {
		t.Errorf("ids = %v stopped = %v, want [another-scene] and StoppedEarly", ids, stopped)
	}
	if hot.Load() != 0 {
		t.Error("detail of a known scene was fetched")
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/video/") {
			http.Error(w, "boom", http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, strings.ReplaceAll(listingHTML, "page=", "x="))
	}))
	defer ts.Close()

	n := 0
	for _, r := range drain(t, testScraper(ts), ts.URL+"/videos", scraper.ListOpts{Workers: 1}) {
		if r.Kind != scraper.KindScene {
			continue
		}
		n++
		if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title == "" || r.Scene.Thumbnail == "" {
			t.Errorf("scene %+v err %v, want a marked listing scene", r.Scene, r.Err)
		}
	}
	if n != 2 {
		t.Errorf("got %d scenes, want 2", n)
	}
}

// A page of only non-scene links is not the end of the listing.
func TestWalkContinuesPastFilteredPage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = fmt.Fprint(w, detailHTML)
		case r.URL.Query().Get("page") == "2":
			_, _ = fmt.Fprint(w, `<div class="video-card__item video"><a class="image-container" href="/video/real-scene"></a></div>`)
		default:
			_, _ = fmt.Fprint(w, `<div class="video-card__item video"><a class="image-container" href="/video/best"></a></div><a href="/videos?page=2">2</a>`)
		}
	}))
	defer ts.Close()

	for _, r := range drain(t, testScraper(ts), ts.URL+"/videos", scraper.ListOpts{Workers: 1}) {
		if r.Kind == scraper.KindScene && r.Scene.ID == "real-scene" {
			return
		}
	}
	t.Error("page 2 was never reached")
}

func TestDescriptionJSONEscapes(t *testing.T) {
	s := &Scraper{cfg: sites[2]}
	body := `<script type="application/ld+json">{"name":"T","description":"Line one\nIt’s \"quoted\" \\ end"}</script>`
	sc := s.parseDetail([]byte(body), listEntry{slug: "x"}, "u")
	if want := "Line one\nIt’s \"quoted\" \\ end"; sc.Description != want {
		t.Errorf("description = %q, want %q", sc.Description, want)
	}
}
