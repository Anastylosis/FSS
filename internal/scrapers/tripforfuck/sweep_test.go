package tripforfuck

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownRoundTrip(t *testing.T) {
	site := newSite(t, 2, 3)
	defer site.Close()
	s := newTestScraper(site.Server)
	const studio = "https://www.tripforfuck.com/"

	first, errs, _, _ := collect(t, s, studio, scraper.ListOpts{Workers: 1})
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
	again, errs, _, stopped := collect(t, s, studio, scraper.ListOpts{Workers: 1, KnownScenes: known})
	if len(again) != 0 || len(errs) != 0 || !stopped || details() != before {
		t.Errorf("second run: scenes=%d errs=%v stopped=%v new detail requests=%d", len(again), errs, stopped, details()-before)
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
	ch, _ := s.ListScenes(ctx, "https://www.tripforfuck.com/", scraper.ListOpts{Workers: 1, Delay: delay})
	for range ch {
	}
	if len(times) < 2 {
		t.Fatalf("requests = %d", len(times))
	}
	if at := times[1].Sub(start); at < delay*9/10 {
		t.Errorf("request 2 came %v after the start, want at least %v", at, delay)
	}
}

// The card gives a title, so a failed detail page keeps the movie; a movie
// the listing names without one is an error only.
func TestFailedDetailWithoutACardTitleSendsOnlyAnError(t *testing.T) {
	site := newSite(t, 1, 1)
	defer site.Close()
	site.failDetail = "/member/movie/123-4/index.html"
	s := newTestScraper(site.Server)
	scenes, errs, _, _ := collect(t, s, "https://www.tripforfuck.com/member/movie/123-4/index.html", scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want no blank-title scene and one error", len(scenes), errs)
	}
}
