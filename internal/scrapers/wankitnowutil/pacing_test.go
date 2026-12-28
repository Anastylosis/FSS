package wankitnowutil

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

// The build-ID request and the request after it (the first listing page, or
// the model JSON) are one pacer slot apart.
func TestBuildIDRequestTakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	scenes := []sceneJSON{{ID: 1, Title: "Scene One", Slug: "scene-one"}}
	modelScenes := map[string][]sceneJSON{"jane-doe": {{ID: 10, Title: "M", Slug: "m"}}}
	for _, path := range []string{"/", "/models/jane-doe"} {
		t.Run(path, func(t *testing.T) {
			inner := newTestServerWithModels(scenes, 1, modelScenes)
			defer inner.Close()
			var log slotLog
			srv := httptest.NewServer(log.wrap(inner.Config.Handler.ServeHTTP))
			defer srv.Close()

			cfg := testCfg
			cfg.BaseURL = srv.URL
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, err := New(cfg).ListScenes(ctx, srv.URL+path, scraper.ListOpts{Delay: delay})
			if err != nil {
				t.Fatal(err)
			}
			for range ch {
			}
			log.check(t, start, delay, 2)
		})
	}
}
