package vixenutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestFilteredURLRequestsADifferentFirstPage(t *testing.T) {
	n := testNode("77", "Only Scene", "only-scene", "2026-01-02T00:00:00.000Z", []string{"Jane"})
	listing := makeListingJSON([]node{n}, 1, 1)
	performer := makePerformerJSON([]node{n}, 1)
	detail := makeDetailJSON(video{
		VideoID: "77", Title: "Only Scene", Slug: "only-scene", Description: "Desc",
		RunLength: "00:10:00", ReleaseDate: "2026-01-02T00:00:00.000Z",
		ModelsSlugged: []modelRef{{Name: "Jane"}}, Directors: []director{{Name: "Dir"}},
	})
	cases := []struct {
		name, path, wantFirst string
	}{
		{"main listing", "/videos", "/videos"},
		{"performer", "/performers/jane", "/performers/jane"},
		{"scene page", "/videos/only-scene", "/videos/only-scene"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			first := ""
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if first == "" {
					first = r.URL.Path
				}
				mu.Unlock()
				switch {
				case strings.HasPrefix(r.URL.Path, "/performers/"):
					_, _ = fmt.Fprint(w, performer)
				case r.URL.Path == "/videos/only-scene":
					_, _ = fmt.Fprint(w, detail)
				default:
					_, _ = fmt.Fprint(w, listing)
				}
			}))
			defer ts.Close()
			s := New(SiteConfig{SiteID: "testsite", Domain: "example.com", StudioName: "Test"})
			s.base = ts.URL
			ch, err := s.ListScenes(context.Background(), ts.URL+c.path, scraper.ListOpts{})
			if err != nil {
				t.Fatal(err)
			}
			scenes := 0
			for r := range ch {
				switch r.Kind {
				case scraper.KindScene:
					scenes++
					if r.Scene.ID != "77" || r.Scene.StudioURL != ts.URL+c.path {
						t.Errorf("scene = %+v", r.Scene)
					}
				case scraper.KindError:
					t.Errorf("error: %v", r.Err)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if first != c.wantFirst {
				t.Errorf("first request = %q, want %q", first, c.wantFirst)
			}
			if scenes != 1 {
				t.Errorf("scenes = %d, want 1", scenes)
			}
		})
	}
}

func TestVideoPageSceneCarriesDetailFields(t *testing.T) {
	detail := makeDetailJSON(video{
		VideoID: "77", Title: "Only Scene", Slug: "only-scene", Description: "Desc",
		RunLength: "00:10:00", Directors: []director{{Name: "Dir"}},
	})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, detail)
	}))
	defer ts.Close()
	s := New(SiteConfig{SiteID: "testsite", Domain: "example.com", StudioName: "Test"})
	s.base = ts.URL
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/videos/only-scene/", scraper.ListOpts{})
	for r := range ch {
		if r.Kind == scraper.KindScene {
			sc := r.Scene
			if sc.Description != "Desc" || sc.Duration != 600 || sc.Director != "Dir" || !strings.HasSuffix(sc.URL, "/videos/only-scene") {
				t.Errorf("scene = %+v", sc)
			}
			return
		}
	}
	t.Error("no scene")
}

func TestVideoPageSlug(t *testing.T) {
	for u, want := range map[string]string{
		"https://vixen.com/videos/some-scene":  "some-scene",
		"https://vixen.com/videos/some-scene/": "some-scene",
		"https://vixen.com/videos":             "",
		"https://vixen.com/videos?page=2":      "",
		"https://vixen.com/performers/jane":    "",
	} {
		if got, _ := videoPageSlug(u); got != want {
			t.Errorf("videoPageSlug(%q) = %q, want %q", u, got, want)
		}
	}
}
