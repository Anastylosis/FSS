package manipulativemedia

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// slotLog records when each request reached the test server.
type slotLog struct {
	mu    sync.Mutex
	times []time.Time
	paths []string
}

func (l *slotLog) wrap(h http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.times = append(l.times, time.Now())
		l.paths = append(l.paths, r.URL.Path)
		l.mu.Unlock()
		h(w, r)
	})
}

// check wants the first request before a slot has passed and request i at least
// i slots after the start. Gaps between arrivals would shrink when one is late.
func (l *slotLog) check(t *testing.T, start time.Time, delay time.Duration, want int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.times) < want {
		t.Fatalf("only %d requests, want at least %d: %v", len(l.times), want, l.paths)
	}
	if first := l.times[0].Sub(start); first >= delay {
		t.Errorf("first request delayed %v", first)
	}
	for i := 1; i < len(l.times); i++ {
		if at, slot := l.times[i].Sub(start), time.Duration(i)*delay; at < slot-delay/10 {
			t.Errorf("request %d (%s) came %v after the start, want at least %d slots (%v)", i, l.paths[i], at, i, slot)
		}
	}
}

// The token request and the first releases page are one pacer slot apart.
func TestTokenRequestTakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	var log slotLog
	ts := httptest.NewServer(log.wrap(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			http.SetCookie(w, &http.Cookie{Name: "instance_token", Value: "tok"})
		case "/v2/releases":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, releasesResponse(1, releaseJSON))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	oldAPI := apiBase
	apiBase = ts.URL + "/v2/releases"
	defer func() { apiBase = oldAPI }()

	s := newScraper(site{id: "mypervyfamily", name: "My Pervy Family", base: ts.URL, matchRe: regexp.MustCompile(`.*`)})
	s.client = ts.Client()
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, err := s.ListScenes(ctx, ts.URL, scraper.ListOpts{Delay: delay})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	log.check(t, start, delay, 2)
}
