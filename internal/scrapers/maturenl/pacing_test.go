package maturenl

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

func TestFirstRequestsTakeOneSlotEach(t *testing.T) {
	const delay = 60 * time.Millisecond
	for _, path := range []string{"/en/updates", "/en/model/9"} {
		t.Run(path, func(t *testing.T) {
			var mu sync.Mutex
			var times []time.Time
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				times = append(times, time.Now())
				mu.Unlock()
				switch {
				case strings.HasPrefix(r.URL.Path, "/en/update/"):
					_, _ = fmt.Fprintf(w, `<h1>Title %s</h1>`, strings.TrimPrefix(r.URL.Path, "/en/update/"))
				case strings.HasPrefix(r.URL.Path, "/en/model/"):
					_, _ = fmt.Fprint(w, `<a href="/en/update/1/a"></a><a href="/en/update/2/b"></a>`)
				case r.URL.Path == "/en/updates/1":
					_, _ = fmt.Fprint(w, listingHTML)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer ts.Close()
			withBase(t, ts)
			s := &Scraper{client: ts.Client()}
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))

			start := time.Now()
			ch, _ := s.ListScenes(ctx, ts.URL+path, scraper.ListOpts{Delay: delay, Workers: 1})
			for range ch {
			}
			mu.Lock()
			defer mu.Unlock()
			if len(times) < 2 {
				t.Fatalf("only %d requests", len(times))
			}
			if first := times[0].Sub(start); first > delay/2 {
				t.Errorf("first request waited %v", first)
			}
			for i := 1; i < len(times); i++ {
				if gap := times[i].Sub(times[i-1]); gap < delay/2 {
					t.Errorf("requests %d and %d are %v apart, want about %v", i, i+1, gap, delay)
				}
			}
		})
	}
}
