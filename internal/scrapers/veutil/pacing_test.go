package veutil

import (
	"context"
	"encoding/json"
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

// Every tag page, the tag-slug lookup and the first posts page are one pacer
// slot apart.
func TestPreWalkRequestsTakeAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	for _, tc := range []struct {
		name, path string
		want       int
	}{
		{"listing", "", 3},
		{"tag page", "/tag/actor", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var log slotLog
			ts := httptest.NewServer(log.wrap(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch r.URL.Path {
				case "/wp-json/wp/v2/tags":
					if r.URL.Query().Get("slug") != "" {
						_, _ = w.Write([]byte(`[{"id":1,"name":"Actor","slug":"actor"}]`))
						return
					}
					w.Header().Set("X-WP-TotalPages", "2")
					n := 1
					if r.URL.Query().Get("page") == "1" {
						n = postsPerPage
					}
					tags := make([]wpTag, n)
					for i := range tags {
						tags[i] = wpTag{ID: i + 1, Name: "T"}
					}
					_ = json.NewEncoder(w).Encode(tags)
				case "/wp-json/wp/v2/posts":
					_, _ = w.Write([]byte(`[]`))
				default:
					http.NotFound(w, r)
				}
			}))
			defer ts.Close()

			s := &Scraper{
				cfg: SiteConfig{
					ID: "mypervmom", Studio: "PervMom", SiteBase: ts.URL,
					MainCategoryID: 1, MatchRe: regexp.MustCompile(`.*`),
				},
				Client: ts.Client(),
			}
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, err := s.ListScenes(ctx, ts.URL+tc.path, scraper.ListOpts{Delay: delay})
			if err != nil {
				t.Fatal(err)
			}
			for range ch {
			}
			log.check(t, start, delay, tc.want)
		})
	}
}
