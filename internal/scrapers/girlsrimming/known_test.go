package girlsrimming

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
	listing, detail := readFixture(t, "listing.html"), readFixture(t, "detail.html")
	var mu sync.Mutex
	details := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/all/video" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write(listing)
		case strings.HasPrefix(r.URL.Path, "/v/"):
			mu.Lock()
			details[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write(detail)
		default:
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer srv.Close()
	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	s := New()
	s.Client = srv.Client()
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return s.ListScenes(context.Background(), srv.URL, o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 3 {
		t.Fatalf("first run emitted %d scenes, want 3", len(first))
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Contains(strings.Join(keys(details), " "), "/v/"+first[0].ID+"-") {
		t.Errorf("detail requested for stored scene %s: %v", first[0].ID, details)
	}
	if len(details) != 2 {
		t.Errorf("one known: %d detail requests, want the other 2: %v", len(details), details)
	}
}

func keys(m map[string]int) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func TestStoredSceneWithBrokenDetailIsNeitherReportedNorMarked(t *testing.T) {
	listing := readFixture(t, "listing.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/all/video" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write(listing)
		case strings.HasPrefix(r.URL.Path, "/v/"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer srv.Close()
	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	s := New()
	s.Client = srv.Client()
	all := map[scraper.SceneKey]bool{}
	for _, it := range parseListing(listing) {
		all[scraper.SceneKey{SiteID: siteID, ID: it.id}] = true
	}
	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{KnownScenes: all})
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		if r.Err != nil {
			t.Errorf("unexpected error: %v", r.Err)
		}
		if r.Kind == scraper.KindScene {
			t.Errorf("stored scene emitted: %+v", r.Scene)
		}
	}
}
