package utgutil

import (
	"context"
	"fmt"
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

// A legacy site's probe requests (up to three) and its year index are
// requests before the walk: each takes a pacer slot.
func TestLegacyPreWalkRequestsTakeAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	page := legacyEntryWithDuration + legacyEntryNoDuration
	index := `<a href="/updates/videos/25">2025</a><a href="/updates/videos/24">2024</a>`
	for _, tc := range []struct {
		name      string
		yearBased bool
		handler   http.HandlerFunc
		want      int
	}{
		{"probes", false, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/updates/videos" {
				_, _ = fmt.Fprint(w, page)
				return
			}
			http.NotFound(w, r)
		}, 3},
		{"years", true, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/updates/videos":
				_, _ = fmt.Fprint(w, index)
			case "/updates/videos/25", "/updates/videos/24":
				_, _ = fmt.Fprint(w, page)
			default:
				http.NotFound(w, r)
			}
		}, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log slotLog
			ts := httptest.NewServer(log.wrap(tc.handler))
			defer ts.Close()
			s := &Scraper{
				client:       ts.Client(),
				cfg:          SiteConfig{SiteID: "testlegacy", Domain: "test.com", StudioName: "Test", Legacy: true, YearBased: tc.yearBased},
				baseOverride: ts.URL,
			}
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, err := s.ListScenes(ctx, ts.URL+"/updates/videos", scraper.ListOpts{Delay: delay})
			if err != nil {
				t.Fatal(err)
			}
			for range ch {
			}
			log.check(t, start, delay, tc.want)
		})
	}
}
