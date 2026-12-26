package ladyboyplay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func read(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{"https://ladyboyplay.com", "http://www.ladyboyplay.com/movies"} {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false", u)
		}
	}
	for _, u := range []string{"https://ladyboyplay.net/", "https://example.com/ladyboyplay.com", ""} {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true", u)
		}
	}
}

func TestRunEndToEnd(t *testing.T) {
	videos, performers := read(t, "videos.json"), read(t, "performers.json")

	// Add an inactive row and an upcoming one: neither is a released scene.
	var raw []map[string]any
	if err := json.Unmarshal(videos, &raw); err != nil {
		t.Fatal(err)
	}
	inactive := map[string]any{"_id": "x1", "alias": "gone", "name": "Gone", "status": "inactive", "type": "recent"}
	upcoming := map[string]any{"_id": "x2", "alias": "soon", "name": "Soon", "status": "active", "type": "upcoming"}
	videos, _ = json.Marshal(append(raw, inactive, upcoming))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/videos":
			_, _ = w.Write(videos)
		case "/api/v1/performers":
			_, _ = w.Write(performers)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := New()
	s.base = srv.URL
	ch, err := s.ListScenes(context.Background(), "https://ladyboyplay.com", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			got = append(got, r.Scene.ID)
			if r.Scene.ID == "626fa9dc35d78c297d55c0fb" {
				sc := r.Scene
				if sc.Title != "BOTTOM FUCK HARD, NO HAND CUM, FACIAL CUM" || sc.Date.Format("2006-01-02") != "2022-05-02" {
					t.Errorf("Title/Date = %q/%v", sc.Title, sc.Date)
				}
				if sc.URL != srv.URL+"/movies/bottom-fuck-hard-no-hand-cum-facial-cum/626fa9dc35d78c297d55c0fb" {
					t.Errorf("URL = %q", sc.URL)
				}
				if len(sc.Performers) != 1 || sc.Performers[0] == "" || sc.Thumbnail == "" {
					t.Errorf("Performers/Thumbnail = %v/%q", sc.Performers, sc.Thumbnail)
				}
			}
		case scraper.KindError:
			t.Errorf("error: %v", r.Err)
		}
	}
	if len(got) != 2 {
		t.Errorf("scenes = %v, want the two released ones", got)
	}
}

func pagedServer(t *testing.T, total int, honourOffset bool) (*httptest.Server, *[]int) {
	t.Helper()
	var mu sync.Mutex
	var offsets []int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		if !honourOffset {
			offset = 0
		}
		switch r.URL.Path {
		case "/api/v1/performers":
			_, _ = w.Write([]byte("[]"))
		case "/api/v1/videos":
			mu.Lock()
			offsets = append(offsets, offset)
			mu.Unlock()
			rows := []map[string]any{}
			for i := offset; i < min(offset+limit, total); i++ {
				rows = append(rows, map[string]any{"_id": fmt.Sprintf("v%d", i), "alias": "a", "name": "V", "status": "active", "type": "recent"})
			}
			_ = json.NewEncoder(w).Encode(rows)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &offsets
}

func countScenes(t *testing.T, s *Scraper) int {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), "https://ladyboyplay.com", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			n++
		case scraper.KindError:
			t.Errorf("error: %v", r.Err)
		}
	}
	return n
}

func TestPagesByOffsetUntilAShortPage(t *testing.T) {
	srv, offsets := pagedServer(t, pageSize+500, true)
	s := New()
	s.base = srv.URL
	if got := countScenes(t, s); got != pageSize+500 {
		t.Errorf("scenes = %d, want %d", got, pageSize+500)
	}
	if len(*offsets) != 2 || (*offsets)[1] != pageSize {
		t.Errorf("video offsets = %v, want [0 %d]", *offsets, pageSize)
	}
}

func TestIgnoredOffsetEndsTheWalk(t *testing.T) {
	srv, offsets := pagedServer(t, pageSize+500, false)
	s := New()
	s.base = srv.URL
	if got := countScenes(t, s); got != pageSize {
		t.Errorf("scenes = %d, want %d", got, pageSize)
	}
	if len(*offsets) != 2 {
		t.Errorf("video requests = %d, want 2", len(*offsets))
	}
}
