package mindundermaster

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A card after the first known one is still a new scene: it must come out
// enriched (tags, price, cast), not as a bare listing record.
func TestCardsAfterKnownCardAreEnriched(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	s := newTestScraper(ts)
	ch, _ := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{
		Workers:  1,
		KnownIDs: map[string]bool{"342": true},
	})
	scenes, errs, stopped := collect(ch)
	if errs != 0 || stopped != 1 || len(scenes) != 1 || scenes[0].ID != "267" {
		t.Fatalf("scenes=%v errs=%d stopped=%d", scenes, errs, stopped)
	}
	if len(scenes[0].Tags) != 2 || len(scenes[0].Performers) != 1 || len(scenes[0].PriceHistory) == 0 {
		t.Errorf("scene not enriched: %+v", scenes[0])
	}
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	// A front that fails one detail page and passes the rest through.
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/video/sorority-harem-342.html" {
			http.NotFound(w, r)
			return
		}
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, ts.URL+r.URL.RequestURI(), nil)
		resp, err := ts.Client().Do(req)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	defer front.Close()
	s := newTestScraper(front)
	ch, _ := s.ListScenes(context.Background(), front.URL, scraper.ListOpts{Workers: 1})
	marked, plain := 0, 0
	for r := range ch {
		if r.Kind != scraper.KindScene {
			continue
		}
		if r.Err != nil {
			marked++
			if r.Scene.ID != "342" || r.Scene.Title == "" {
				t.Errorf("degraded scene lost listing fields: %+v", r.Scene)
			}
		} else {
			plain++
		}
	}
	if marked != 1 || plain != 1 {
		t.Errorf("marked=%d plain=%d, want 1 and 1", marked, plain)
	}
}
