package pantheon

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownRoundTripEveryMode(t *testing.T) {
	for _, path := range []string{"/scenes", "/scenes/category/3-bears", "/profile/609-mack-austin"} {
		t.Run(path, func(t *testing.T) {
			site := newSite(t, 2, 3)
			defer site.Close()
			s := newTestScraper(site.Server)
			url := "https://www.hotoldermale.com" + path

			first, errs, _, _ := collect(t, s, url, scraper.ListOpts{Workers: 1})
			if len(first) != 6 || len(errs) != 0 {
				t.Fatalf("first run: scenes=%d errs=%v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, sc := range first {
				known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
			}
			details := func() int {
				n := 0
				for _, sc := range first {
					n += site.count(strings.TrimPrefix(sc.URL, site.URL))
				}
				return n
			}
			before := details()
			again, errs, _, stopped := collect(t, s, url, scraper.ListOpts{Workers: 1, KnownScenes: known})
			if len(again) != 0 || len(errs) != 0 || !stopped || details() != before {
				t.Errorf("second run: scenes=%d errs=%v stopped=%v new detail requests=%d", len(again), errs, stopped, details()-before)
			}
		})
	}
}

func TestFirstListingRequestTakesAPacerSlot(t *testing.T) {
	const delay = 100 * time.Millisecond
	site := newSite(t, 1, 2)
	defer site.Close()
	var mu sync.Mutex
	var times []time.Time
	inner := site.Config.Handler
	site.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		inner.ServeHTTP(w, r)
	})
	s := newTestScraper(site.Server)

	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, _ := s.ListScenes(ctx, "https://www.hotoldermale.com/scenes", scraper.ListOpts{Workers: 1, Delay: delay})
	for range ch {
	}
	if len(times) < 2 {
		t.Fatalf("requests = %d", len(times))
	}
	if at := times[1].Sub(start); at < delay*9/10 {
		t.Errorf("request 2 came %v after the start, want at least %v", at, delay)
	}
}
