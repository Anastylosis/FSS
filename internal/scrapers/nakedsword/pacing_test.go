package nakedsword

import (
	"context"
	"net/http"
	"net/http/httptest"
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

// check wants the first request immediate and every later one at least a slot
// after the previous.
func (l *slotLog) check(t *testing.T, start time.Time, delay time.Duration, want int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.times) < want {
		t.Fatalf("only %d requests, want at least %d: %v", len(l.times), want, l.paths)
	}
	if first := l.times[0].Sub(start); first > delay/2 {
		t.Errorf("first request delayed %v", first)
	}
	for i := 1; i < len(l.times); i++ {
		if gap := l.times[i].Sub(l.times[i-1]); gap < delay*9/10 {
			t.Errorf("request %d (%s) followed request %d by %v, want at least one slot (%v)", i, l.paths[i], i-1, gap, delay)
		}
	}
}

// The token request, the studio's name and the first feed page are each one
// pacer slot apart.
func TestStudioDetailsRequestTakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	api := newStubAPI(t, 1)
	var log slotLog
	ts := httptest.NewServer(log.wrap(func(w http.ResponseWriter, r *http.Request) {
		api.Config.Handler.ServeHTTP(w, r)
	}))
	defer ts.Close()
	orig := apiBase
	apiBase = ts.URL
	defer func() { apiBase = orig }()

	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, err := s.ListScenes(ctx, "https://www.nakedsword.com/studios/23749/nakedsword-x-rhyheim", scraper.ListOpts{Delay: delay})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	log.check(t, start, delay, 3)
}

func TestTokenRequestTakesAPacerSlotOnMainCatalogue(t *testing.T) {
	const delay = 60 * time.Millisecond
	api := newStubAPI(t, 1)
	var log slotLog
	ts := httptest.NewServer(log.wrap(func(w http.ResponseWriter, r *http.Request) {
		api.Config.Handler.ServeHTTP(w, r)
	}))
	defer ts.Close()
	orig := apiBase
	apiBase = ts.URL
	defer func() { apiBase = orig }()

	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, err := s.ListScenes(ctx, "https://www.nakedsword.com/", scraper.ListOpts{Delay: delay})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	log.check(t, start, delay, 2)
}
