package goldwinpass

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func TestMatchesURL(t *testing.T) {
	s := New()
	for u, want := range map[string]bool{
		"https://www.goldwinpass.com/tour/":               true,
		"http://goldwinpass.com/tour/updates/page_5.html": true,
		"https://goldwinpass.com/videos":                  true,
		"https://example.com/":                            false,
		"https://goldwinpass.com.example.com/":            false,
	} {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

// Every old tour URL without a model leads to the whole catalogue.
func TestOldListingURL(t *testing.T) {
	page, err := os.ReadFile("testdata/videos.html")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/videos?page=1" {
			t.Errorf("unexpected request %s", r.URL.RequestURI())
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(page)
	}))
	defer ts.Close()

	studioURL := "https://www.goldwinpass.com/tour/updates/page_5.html"
	scenes := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return newScraper(ts.URL).ListScenes(context.Background(), studioURL, o)
	}, scraper.ListOpts{})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	sc := scenes[0]
	if sc.ID != "exotic-sex-in-nature" || sc.SiteID != "goldwinpass" || sc.Studio != "GoldwinPass" || sc.StudioURL != studioURL ||
		sc.Title != "Exotic sex in nature" || sc.Duration != 504 || sc.Description != "" ||
		!sc.Date.Equal(time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("scene = %+v", sc)
	}
}
