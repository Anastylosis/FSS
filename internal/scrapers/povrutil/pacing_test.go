package povrutil

import (
	"context"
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

// The export request and the first listing page are one pacer slot apart.
func TestExportRequestTakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	var log slotLog
	ts := httptest.NewServer(log.wrap(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/export/videos.json" {
			_, _ = w.Write([]byte(`[]`))
			return
		}
		_, _ = w.Write([]byte(`<html><body></body></html>`))
	}))
	defer ts.Close()

	s := &Scraper{
		cfg: SiteConfig{
			ID: "milfvr", Studio: "MilfVR", SiteBase: ts.URL,
			MatchRe: regexp.MustCompile(`.*`),
		},
		Client: ts.Client(),
	}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, err := s.ListScenes(ctx, ts.URL+"/studio/", scraper.ListOpts{Delay: delay})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	log.check(t, start, delay, 2)
}
