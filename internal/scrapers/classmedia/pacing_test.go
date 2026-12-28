package classmedia

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func checkSlots(t *testing.T, mu *sync.Mutex, times []time.Time, paths []string, start time.Time, delay time.Duration, want int) {
	t.Helper()
	mu.Lock()
	defer mu.Unlock()
	if len(times) < want {
		t.Fatalf("only %d requests, want at least %d: %v", len(times), want, paths)
	}
	if first := times[0].Sub(start); first >= delay {
		t.Errorf("first request delayed %v", first)
	}
	for i := 1; i < len(times); i++ {
		if at, slot := times[i].Sub(start), time.Duration(i)*delay; at < slot-delay/10 {
			t.Errorf("request %d (%s) came %v after the start, want at least %d slots (%v)", i, paths[i], at, i, slot)
		}
	}
}

// rewriteTo sends every request to the test server, whatever host it names.
type rewriteTo struct{ base string }

func (r rewriteTo) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := url.Parse(r.base)
	if err != nil {
		return nil, err
	}
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	return http.DefaultTransport.RoundTrip(req)
}

// The sitemap request takes its own pacer slot, so the next
// request is one slot after it.
func TestPreWalkRequestTakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	cases := []struct {
		name string
		s    *Scraper
		path string
		body func(base string) string
	}{
		{"subspaceland", NewSubspaceland(), "/sitemap.xml", func(string) string {
			return `<urlset><url><loc>https://www.subspaceland.com/video/jane/one</loc></url></urlset>`
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var times []time.Time
			var paths []string
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				times = append(times, time.Now())
				paths = append(paths, r.URL.Path)
				mu.Unlock()
				if r.URL.Path == tc.path {
					_, _ = fmt.Fprint(w, tc.body(""))
					return
				}
				_, _ = fmt.Fprint(w, "<html><body></body></html>")
			}))
			defer ts.Close()

			tc.s.Client = &http.Client{Transport: rewriteTo{ts.URL}}
			tc.s.cfg.base = ts.URL
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
			start := time.Now()
			ch, err := tc.s.ListScenes(ctx, ts.URL, scraper.ListOpts{Delay: delay})
			if err != nil {
				t.Fatal(err)
			}
			for range ch {
			}
			checkSlots(t, &mu, times, paths, start, delay, 2)
		})
	}
}
