package laceystarr

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func newServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	files := map[string]string{
		"/videos?page=1":                       "videos_p1.html",
		"/videos?page=2":                       "videos_p2.html",
		"/models/lila-storm":                   "model.html",
		"/dvds/granny-loves-the-black-cock-03": "dvd.html",
	}
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		name, ok := files[r.URL.RequestURI()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Error(err)
		}
		_, _ = w.Write(b)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func collect(t *testing.T, studioURL, base string, opts scraper.ListOpts) []models.Scene {
	t.Helper()
	ch, err := newScraper(base).ListScenes(context.Background(), studioURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	scenes, _ := testutil.CollectScenesWithStop(t, ch)
	return scenes
}

func ids(scenes []models.Scene) []string {
	var out []string
	for _, sc := range scenes {
		out = append(out, sc.ID)
	}
	return out
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://www.laceystarr.com",
		"https://laceystarr.com/",
		"https://www.laceystarr.com/videos",
		"https://www.laceystarr.com/granny/updates.php",
		"https://www.laceystarr.com/granny/model-lila-storm.php",
		"https://www.laceystarr.com/granny/dvd-19.php",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("should match %s", u)
		}
	}
	for _, u := range []string{"https://www.laceystarr.co.uk/", "https://www.notlaceystarr.com/"} {
		if s.MatchesURL(u) {
			t.Errorf("should not match %s", u)
		}
	}
}

// The IDs are the ones the old tour's cards gave the same four scenes.
func TestListingWalk(t *testing.T) {
	srv, hits := newServer(t)
	studioURL := "https://www.laceystarr.com/granny/updates.php"
	scenes := collect(t, studioURL, srv.URL, scraper.ListOpts{})
	if got := ids(scenes); !reflect.DeepEqual(got, []string{"16136", "16179", "16090", "12266"}) || hits.Load() != 2 {
		t.Fatalf("IDs = %v in %d requests", got, hits.Load())
	}
	sc := scenes[1]
	if sc.SiteID != "laceystarr" || sc.Studio != "Lacey Starr" || sc.StudioURL != studioURL ||
		sc.Title != "Madam Lacey Corrects Lila" || sc.URL != srv.URL+"/videos/madam-lacey-corrects-lila" ||
		sc.Duration != 728 || !sc.Date.Equal(time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)) ||
		sc.Description != "Madam Lacey knows when a good spanking is needed!" ||
		!strings.HasSuffix(sc.Thumbnail, "/16179-4x.jpg") ||
		!reflect.DeepEqual(sc.Performers, []string{"Lacey Starr", "Lila Storm"}) {
		t.Errorf("scene = %+v", sc)
	}
}

func TestModelAndDVD(t *testing.T) {
	srv, _ := newServer(t)
	for studioURL, want := range map[string][]string{
		"https://www.laceystarr.com/granny/model-lila-storm.php":         {"16179", "16100"},
		"https://www.laceystarr.com/models/lila-storm":                   {"16179", "16100"},
		"https://www.laceystarr.com/dvds/granny-loves-the-black-cock-03": {"8797", "11136", "11703", "11550"},
	} {
		if got := ids(collect(t, studioURL, srv.URL, scraper.ListOpts{})); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: IDs = %v, want %v", studioURL, got, want)
		}
	}
}

func TestOldDVDURLIsAnError(t *testing.T) {
	_, err := New().ListScenes(context.Background(), "https://www.laceystarr.com/granny/dvd-19.php", scraper.ListOpts{})
	if err == nil || !strings.Contains(err.Error(), "/dvds/{slug}") {
		t.Fatalf("err = %v", err)
	}
}

func TestKnownIDsStopsEarly(t *testing.T) {
	srv, hits := newServer(t)
	scenes := collect(t, "https://www.laceystarr.com", srv.URL, scraper.ListOpts{KnownIDs: map[string]bool{"16090": true}})
	if len(scenes) != 2 || hits.Load() != 1 {
		t.Errorf("%d scenes in %d requests, want 2 in 1", len(scenes), hits.Load())
	}
}
