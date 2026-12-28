package sexlikereal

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

func TestFirstListingRequestsTakeOneSlotEach(t *testing.T) {
	const delay = 150 * time.Millisecond
	for name, opts := range map[string]scraper.ListOpts{
		"parallel": {Workers: 1},
		"serial":   {Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "sexlikereal", ID: "999"}: true}},
	} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			var times []time.Time
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("page") == "" {
					http.NotFound(w, r)
					return
				}
				var page int
				_, _ = fmt.Sscanf(r.URL.Query().Get("page"), "%d", &page)
				mu.Lock()
				times = append(times, time.Now())
				mu.Unlock()
				_, _ = fmt.Fprintf(w, `{"data":[{"id":%d,"title":"T","label":"t-%d","fullVideoLength":10}],`+
					`"meta":{"pagination":{"page":%d,"perPage":36,"totalCount":3,"totalPages":3}}}`, page, page, page)
			}))
			defer ts.Close()
			s := &Scraper{client: ts.Client(), apiBaseURL: ts.URL}
			o := opts
			o.Delay = delay
			ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))

			start := time.Now()
			ch, _ := s.ListScenes(ctx, "https://www.sexlikereal.com/scenes", o)
			for range ch {
			}
			mu.Lock()
			defer mu.Unlock()
			if len(times) < 3 {
				t.Fatalf("only %d listing requests", len(times))
			}
			if first := times[0].Sub(start); first > delay/2 {
				t.Errorf("first request waited %v", first)
			}
			for i := 1; i < len(times); i++ {
				if gap := times[i].Sub(times[i-1]); gap < delay/2 {
					t.Errorf("listing requests %d and %d are %v apart, want about %v", i, i+1, gap, delay)
				}
			}
		})
	}
}
