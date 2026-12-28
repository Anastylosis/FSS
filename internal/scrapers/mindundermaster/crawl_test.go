package mindundermaster

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestIndexRequestsArePaced(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	var mu sync.Mutex
	var times []time.Time
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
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
	const delay = 60 * time.Millisecond
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	s := newTestScraper(front)
	start := time.Now()
	ch, _ := s.ListScenes(ctx, front.URL, scraper.ListOpts{Workers: 1, Delay: delay})
	collect(ch)
	slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
	if len(times) < 6 {
		t.Fatalf("only %d requests", len(times))
	}
	for i := 1; i < len(times); i++ {
		if at := times[i].Sub(start); at < time.Duration(i)*delay-delay/10 {
			t.Errorf("request %d came %v after the start, want at least %v", i, at, time.Duration(i)*delay)
		}
	}
}

func TestRoundTripKnownScenesOnly(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()
	var hits atomic.Int32
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.RequestURI()
		for _, pre := range []string{"/channels/1/x/", "/search/tag/"} {
			if strings.HasPrefix(r.URL.Path, pre) {
				path = "/videos/" + strings.TrimPrefix(r.URL.Path, pre)
			}
		}
		if strings.HasPrefix(r.URL.Path, "/video/") || r.URL.Path == "/rss" ||
			strings.HasPrefix(r.URL.Path, "/models/") && r.URL.Path != "/models/payton-preslee-91.html" {
			hits.Add(1)
		}
		req, _ := http.NewRequestWithContext(r.Context(), r.Method, ts.URL+path, nil)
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
	for _, mode := range []string{"/", "/channels/1/x/", "/search/tag/", "/models/payton-preslee-91.html"} {
		t.Run(mode, func(t *testing.T) {
			ch, _ := s.ListScenes(context.Background(), front.URL+mode, scraper.ListOpts{Workers: 1})
			first, _, _ := collect(ch)
			if len(first) == 0 {
				t.Fatal("first run emitted nothing")
			}
			known := map[scraper.SceneKey]bool{}
			for _, sc := range first {
				known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
			}
			hits.Store(0)
			ch, _ = s.ListScenes(context.Background(), front.URL+mode, scraper.ListOpts{Workers: 1, KnownScenes: known})
			again, errs, stopped := collect(ch)
			if len(again) != 0 || errs != 0 || stopped != 1 || hits.Load() != 0 {
				t.Errorf("second run: %d scenes, %d errors, %d stopped, %d detail/index hits", len(again), errs, stopped, hits.Load())
			}
		})
	}
}

// A failed index leaves some scene's date or cast unknown, and the pages do not
// say whose, so every scene of the run is stored marked and the run reports it.
func TestFailedIndexIsReported(t *testing.T) {
	for _, failPath := range []string{"/rss", "/models/vienna-rose-90.html", "/models/page1.html"} {
		t.Run(failPath, func(t *testing.T) {
			ts := newTestServer(t)
			defer ts.Close()
			front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == failPath {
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
			scenes, marked, errs := 0, 0, 0
			for r := range ch {
				switch r.Kind {
				case scraper.KindError:
					errs++
				case scraper.KindScene:
					scenes++
					if r.Err != nil {
						marked++
					}
				}
			}
			// The feed only carries dates: one error, no marks. A cast
			// failure marks every scene.
			wantMarked, wantErrs := 2, 0
			if failPath == "/rss" {
				wantMarked, wantErrs = 0, 1
			}
			if scenes != 2 || marked != wantMarked || errs != wantErrs {
				t.Errorf("scenes=%d marked=%d errs=%d, want 2, %d and %d", scenes, marked, errs, wantMarked, wantErrs)
			}
		})
	}
}
