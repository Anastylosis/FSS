package philflash

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// countingProxy fronts backend and counts requests per path.
func countingProxy(t *testing.T, backend *httptest.Server) (*httptest.Server, func() map[string]int) {
	t.Helper()
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	rp := httputil.NewSingleHostReverseProxy(target)
	var mu sync.Mutex
	hits := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() map[string]int {
		mu.Lock()
		defer mu.Unlock()
		cp := map[string]int{}
		for k, v := range hits {
			cp[k] = v
		}
		return cp
	}
}

// roundTripNoDetail runs KnownRoundTrip and checks that a known scene's page
// is never requested: run 2 knows every scene, run 3 only the first.
func roundTripNoDetail(t *testing.T, run func(scraper.ListOpts) (<-chan scraper.SceneResult, error), snapshot func() map[string]int) {
	t.Helper()
	var snaps []map[string]int
	scenes := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		snaps = append(snaps, snapshot())
		return run(o)
	}, scraper.ListOpts{})
	snaps = append(snaps, snapshot())
	path := func(sc models.Scene) string {
		u, err := url.Parse(sc.URL)
		if err != nil {
			t.Fatal(err)
		}
		return u.Path
	}
	// snaps[i] is the cumulative count before run i+1 (the last is after run 3).
	delta := func(run int, p string) int { return snaps[run+1][p] - snaps[run][p] }
	for _, sc := range scenes {
		if n := delta(1, path(sc)); n != 0 {
			t.Errorf("all known: %s requested %d times", path(sc), n)
		}
	}
	if n := delta(2, path(scenes[0])); n != 0 {
		t.Errorf("one known: %s requested %d times", path(scenes[0]), n)
	}
}

func TestKnownRoundTripSitemap(t *testing.T) {
	backend := newTestServer(t, nil)
	defer backend.Close()
	srv, snapshot := countingProxy(t, backend)
	s := testScraper(srv)
	roundTripNoDetail(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(t.Context(), "https://phil-flash.com/", o)
	}, snapshot)
}

func TestKnownRoundTripKariSweets(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == kariListPath:
			_, _ = w.Write(fixture(t, "kari_listing.html"))
		case r.URL.Path == "/latest-updates/261/twerking-on-a-stripper-pole.php":
			_, _ = w.Write(fixture(t, "kari_video.html"))
		case strings.HasPrefix(r.URL.Path, "/latest-updates/"):
			_, _ = w.Write(fixture(t, "kari_photo.html"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()
	srv, snapshot := countingProxy(t, backend)
	s := NewKariSweets()
	s.client = srv.Client()
	s.base = srv.URL
	roundTripNoDetail(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(t.Context(), "https://karisweets.com/", o)
	}, snapshot)
}
