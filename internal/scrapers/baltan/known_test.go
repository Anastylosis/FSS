package baltan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownScenesRoundTripSkipsDetail(t *testing.T) {
	listing, detail := read(t, "listing.html"), read(t, "detail.html")
	var mu sync.Mutex
	details := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/items/detail/") {
			mu.Lock()
			details[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write(detail)
			return
		}
		_, _ = w.Write(listing)
	}))
	defer srv.Close()
	baseOverride = srv.URL
	defer func() { baseOverride = "" }()

	s := newScraper(sites[0])
	s.Client = srv.Client()
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return s.ListScenes(context.Background(), s.base()+"/items/search", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 2 {
		t.Fatalf("first run emitted %d scenes, want 2", len(first))
	}
	mu.Lock()
	defer mu.Unlock()
	if details["/items/detail/"+first[0].ID] != 0 {
		t.Errorf("detail requested for stored scene %s: %v", first[0].ID, details)
	}
	if len(details) != 1 {
		t.Errorf("one known: %d detail requests, want 1: %v", len(details), details)
	}
}

func TestStoredSceneWithBrokenDetailIsNeitherReportedNorMarked(t *testing.T) {
	listing, detail := read(t, "listing.html"), read(t, "detail.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/items/detail/TEST001":
			w.WriteHeader(http.StatusNotFound)
		case "/items/detail/TEST002":
			_, _ = w.Write(detail)
		default:
			_, _ = w.Write(listing)
		}
	}))
	defer srv.Close()
	baseOverride = srv.URL
	defer func() { baseOverride = "" }()

	s := newScraper(sites[0])
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "baltan", ID: "TEST001"}: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range ch {
		if r.Err != nil {
			t.Errorf("unexpected error: %v", r.Err)
		}
		if r.Kind == scraper.KindScene {
			n++
			if r.Scene.ID != "TEST002" || r.Scene.DetailMissing {
				t.Errorf("scene = %+v", r.Scene)
			}
		}
	}
	if n != 1 {
		t.Errorf("got %d scenes, want 1", n)
	}
}
