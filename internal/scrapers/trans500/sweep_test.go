package trans500

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func detailTotal(site *stubSite) int {
	site.mu.Lock()
	defer site.mu.Unlock()
	n := 0
	for _, c := range site.detailHits {
		n += c
	}
	return n
}

func TestKnownRoundTripEveryMode(t *testing.T) {
	for _, path := range []string{"", "/tour3/category.php?id=3", "/tour3/models/pamela.html"} {
		t.Run(path, func(t *testing.T) {
			site := catalogueServer(t)
			defer site.Close()
			s := newTestScraper(site.Server)

			first, errs, _ := collect(t, s, site.URL+path, scraper.ListOpts{Workers: 1})
			if len(first) == 0 || len(errs) != 0 {
				t.Fatalf("first run: scenes=%d errs=%v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, sc := range first {
				known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
			}
			before := detailTotal(site)

			ch, _ := s.ListScenes(context.Background(), site.URL+path, scraper.ListOpts{Workers: 1, KnownScenes: known})
			scenes, stopped := 0, false
			for r := range ch {
				switch r.Kind {
				case scraper.KindScene:
					scenes++
				case scraper.KindError:
					t.Errorf("second run error: %v", r.Err)
				case scraper.KindStoppedEarly:
					stopped = true
				}
			}
			if scenes != 0 || !stopped || detailTotal(site) != before {
				t.Errorf("second run: scenes=%d stopped=%v new detail requests=%d", scenes, stopped, detailTotal(site)-before)
			}
		})
	}
}

func TestFirstListingRequestTakesAPacerSlot(t *testing.T) {
	const delay = 100 * time.Millisecond
	site := catalogueServer(t)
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
	ch, _ := s.ListScenes(ctx, site.URL, scraper.ListOpts{Workers: 1, Delay: delay})
	for range ch {
	}
	if len(times) < 2 {
		t.Fatalf("requests = %d", len(times))
	}
	if at := times[1].Sub(start); at < delay*9/10 {
		t.Errorf("request 2 came %v after the start, want at least %v", at, delay)
	}
}
