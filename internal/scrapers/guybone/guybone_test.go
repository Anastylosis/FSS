package guybone

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestApplyDetail(t *testing.T) {
	var sc models.Scene
	applyDetail(&sc, fixture(t, "video.html"))
	if sc.Title != "Adam Tops Robin Raw" || !sc.Date.Equal(time.Date(2024, 2, 14, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("Title/Date = %q %v", sc.Title, sc.Date)
	}
	if len(sc.Performers) != 2 || sc.Performers[0] != "Adam Surge" || sc.Performers[1] != "Robin Pierce" {
		t.Errorf("Performers = %v", sc.Performers)
	}
	if !strings.HasPrefix(sc.Description, "Off the bat, Adam and Robin") || !strings.HasSuffix(sc.Thumbnail, "gba0267.jpg") {
		t.Errorf("Description = %q, Thumbnail = %q", sc.Description, sc.Thumbnail)
	}
}

func TestRunPagesThroughThePostForm(t *testing.T) {
	list, video := fixture(t, "list.html"), fixture(t, "video.html")
	var starts []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/list_videos" && r.Method == http.MethodPost:
			b, _ := io.ReadAll(r.Body)
			starts = append(starts, string(b))
			if string(b) == "start=0" {
				_, _ = w.Write([]byte(list))
				return
			}
			_, _ = w.Write([]byte("<html></html>"))
		case strings.HasPrefix(r.URL.Path, "/video/cumpilation_26"):
			http.Error(w, "x", http.StatusInternalServerError)
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = w.Write([]byte(video))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	ch, _ := New().ListScenes(context.Background(), "https://guybone.com/", scraper.ListOpts{})
	scenes, errs := 0, 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.StudioURL != "https://guybone.com/" {
				t.Errorf("StudioURL = %q", r.Scene.StudioURL)
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 3 || errs != 1 {
		t.Errorf("scenes=%d errs=%d", scenes, errs)
	}
	if len(starts) != 2 || starts[1] != "start=36" {
		t.Errorf("POST bodies = %v", starts)
	}
}

func TestKnownScenesRoundTripSkipsDetail(t *testing.T) {
	list, video := fixture(t, "list.html"), fixture(t, "video.html")
	page2 := strings.ReplaceAll(list, `href="/video/`, `href="/video/p2-`)
	var mu sync.Mutex
	details := map[string]int{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/list_videos" && r.Method == http.MethodPost:
			b, _ := io.ReadAll(r.Body)
			switch string(b) {
			case "start=0":
				_, _ = w.Write([]byte(list))
			case "start=36":
				_, _ = w.Write([]byte(page2))
			default:
				_, _ = w.Write([]byte("<html></html>"))
			}
		case strings.HasPrefix(r.URL.Path, "/video/"):
			mu.Lock()
			details[r.URL.Path]++
			mu.Unlock()
			_, _ = w.Write([]byte(video))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return New().ListScenes(context.Background(), "https://guybone.com/", o)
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
