package belamionline

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

type reqLog struct {
	mu    sync.Mutex
	paths []string
	times []time.Time
}

func (l *reqLog) add(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.paths = append(l.paths, r.URL.Path)
	l.times = append(l.times, time.Now())
}

func (l *reqLog) count(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, p := range l.paths {
		if strings.Contains(p, sub) {
			n++
		}
	}
	return n
}

// tourServer serves a roster, one listing page per section (cards 100*k+1..3)
// and a model page.
func tourServer(log *reqLog, rosterStatus func() int) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		switch {
		case strings.HasPrefix(r.URL.Path, "/models.aspx"):
			if st := rosterStatus(); st != 200 {
				w.WriteHeader(st)
				return
			}
			if r.URL.Query().Get("page") == "" {
				_, _ = fmt.Fprint(w, `<span class="label">Dano Smith</span>`)
			}
		case strings.HasPrefix(r.URL.Path, "/modelsindex.aspx"):
			_, _ = fmt.Fprint(w, testCard(901, "5/27/2026")+testCard(902, "5/27/2026"))
		default:
			if r.URL.Query().Get("page") != "" {
				return
			}
			base := 0
			for i, sec := range sections {
				if strings.Contains(r.URL.Path, sec.page) {
					base = (i + 1) * 100
				}
			}
			_, _ = fmt.Fprint(w, testCard(base+1, "5/27/2026")+testCard(base+2, "5/27/2026"))
		}
	}))
}

func drain(ch <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs, stopped int) {
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	return
}

func TestKnownScenesRoundTrip(t *testing.T) {
	for _, mode := range []struct{ name, path string }{
		{"all sections", ""},
		{"one section", "/latestsolos.aspx"},
		{"model", "/modelsindex.aspx?ModelID=7"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			log := &reqLog{}
			ts := tourServer(log, func() int { return 200 })
			defer ts.Close()
			s := New()
			s.Client = ts.Client()
			s.base = ts.URL

			ch, _ := s.ListScenes(context.Background(), ts.URL+mode.path, scraper.ListOpts{})
			first, errs, _ := drain(ch)
			if len(first) == 0 || errs != 0 {
				t.Fatalf("first run: %d scenes, %d errors", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			ch, _ = s.ListScenes(context.Background(), ts.URL+mode.path, scraper.ListOpts{KnownScenes: known})
			again, errs, stopped := drain(ch)
			if len(again) != 0 || errs != 0 || stopped < 1 {
				t.Errorf("second run: %d scenes, %d errors, %d StoppedEarly; want 0, 0, at least 1", len(again), errs, stopped)
			}
			if n := log.count("playvideo"); n != 0 {
				t.Errorf("%d detail requests", n)
			}
		})
	}
}

func TestKnownSceneWithBadDateIsNotReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/models.aspx") && r.URL.Query().Get("page") == "" {
			_, _ = fmt.Fprint(w, testCard(1, "13/45/2026"))
		}
	}))
	defer ts.Close()
	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "1"}: true}}
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/latestsolos.aspx", opts)
	scenes, errs, _ := drain(ch)
	if len(scenes) != 0 || errs != 0 {
		t.Errorf("known scene: %d scenes, %d errors, want none", len(scenes), errs)
	}
}

// The scraper is a process-wide singleton: one failed index fetch must not mark
// every later run's scenes.
func TestFailedRosterIsNotCached(t *testing.T) {
	log := &reqLog{}
	var mu sync.Mutex
	fail := true
	ts := tourServer(log, func() int {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return http.StatusInternalServerError
		}
		return 200
	})
	defer ts.Close()
	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	url := ts.URL + "/latestsolos.aspx"

	ch, _ := s.ListScenes(context.Background(), url, scraper.ListOpts{})
	first, _, _ := drain(ch)
	for _, r := range first {
		if !r.Scene.DetailMissing {
			t.Fatalf("scene %s not marked after a failed index", r.Scene.ID)
		}
	}
	mu.Lock()
	fail = false
	mu.Unlock()
	ch, _ = s.ListScenes(context.Background(), url, scraper.ListOpts{})
	second, errs, _ := drain(ch)
	if len(second) == 0 || errs != 0 {
		t.Fatalf("second run: %d scenes, %d errors", len(second), errs)
	}
	for _, r := range second {
		if r.Scene.DetailMissing {
			t.Errorf("scene %s still marked: the failed index was cached", r.Scene.ID)
		}
	}
}

func TestRosterRequestsArePaced(t *testing.T) {
	log := &reqLog{}
	ts := tourServer(log, func() int { return 200 })
	defer ts.Close()
	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	const delay = 80 * time.Millisecond
	start := time.Now()
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/latestsolos.aspx", scraper.ListOpts{Delay: delay})
	drain(ch)
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.times) < 3 {
		t.Fatalf("only %d requests", len(log.times))
	}
	for i := 1; i < len(log.times); i++ {
		if at := log.times[i].Sub(start); at < time.Duration(i)*delay-delay/10 {
			t.Errorf("request %d (%s) came %v after the start, want at least %v", i, log.paths[i], at, time.Duration(i)*delay)
		}
	}
}

// With the run's pacer every request is one slot after the previous one: the
// roster requests and each section's page 1 included, none waiting two slots.
func TestRequestsAreOneSlotApartOnThePacer(t *testing.T) {
	const delay = 100 * time.Millisecond
	for _, mode := range []struct{ name, path string }{
		{"all sections", ""},
		{"model", "/modelsindex.aspx?ModelID=7"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			log := &reqLog{}
			ts := tourServer(log, func() int { return 200 })
			defer ts.Close()
			s := New()
			s.Client = ts.Client()
			s.base = ts.URL
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, _ := s.ListScenes(ctx, ts.URL+mode.path, scraper.ListOpts{Delay: delay})
			drain(ch)
			log.mu.Lock()
			defer log.mu.Unlock()
			if len(log.times) < 3 {
				t.Fatalf("only %d requests", len(log.times))
			}
			if first := log.times[0].Sub(start); first >= delay {
				t.Errorf("first request delayed %v", first)
			}
			for i := 1; i < len(log.times); i++ {
				at, gap := log.times[i].Sub(start), log.times[i].Sub(log.times[i-1])
				if at < time.Duration(i)*delay-delay/10 || gap > delay*19/10 {
					t.Errorf("request %d (%s) came %v after the start and %v after request %d, want one slot (%v) each", i, log.paths[i], at, gap, i-1, delay)
				}
			}
		})
	}
}
