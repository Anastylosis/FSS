package mysatin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

type countingTour struct {
	*Scraper
	mu      sync.Mutex
	times   []time.Time
	details int
}

func newCountingTour(t *testing.T) *countingTour {
	t.Helper()
	pages := map[string]string{
		"/updates":          "updates.html",
		"/updates2.html":    "updates2.html",
		"/models":           "models.html",
		"/models/Bex-White": "model.html",
		"/models/Bad-Dolly": "model.html",
	}
	ct := &countingTour{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ct.mu.Lock()
		ct.times = append(ct.times, time.Now())
		ct.mu.Unlock()
		name := pages[r.URL.Path]
		if strings.HasPrefix(r.URL.Path, "/free-satin-gallery/") {
			ct.mu.Lock()
			ct.details++
			ct.mu.Unlock()
			name = "detail.html"
		}
		if name == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(readFixture(t, name))
	}))
	t.Cleanup(srv.Close)
	ct.Scraper = New(sites[0])
	ct.base = srv.URL
	ct.client = srv.Client()
	return ct
}

func (ct *countingTour) run(ctx context.Context, studioURL string, opts scraper.ListOpts) *walkOut {
	opts.Workers = 1
	ch, _ := ct.ListScenes(ctx, studioURL, opts)
	o := &walkOut{}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			o.scenes = append(o.scenes, r)
		case scraper.KindError:
			o.errs = append(o.errs, r.Err)
		case scraper.KindStoppedEarly:
			o.stopped = true
		}
	}
	return o
}

func TestKnownRoundTripEveryMode(t *testing.T) {
	for _, studioURL := range []string{"https://www.mysatin.com/", "https://www.mysatin.com/models/Bex-White"} {
		t.Run(studioURL, func(t *testing.T) {
			ct := newCountingTour(t)
			first := ct.run(context.Background(), studioURL, scraper.ListOpts{})
			if len(first.scenes) == 0 || len(first.errs) != 0 {
				t.Fatalf("first run: scenes=%d errs=%v", len(first.scenes), first.errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first.scenes {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			details := ct.details
			again := ct.run(context.Background(), studioURL, scraper.ListOpts{KnownScenes: known})
			if len(again.scenes) != 0 || len(again.errs) != 0 || !again.stopped || ct.details != details {
				t.Errorf("second run: scenes=%d errs=%v stopped=%v new detail requests=%d", len(again.scenes), again.errs, again.stopped, ct.details-details)
			}
		})
	}
}

func TestModelModeFirstRequestIsNotDelayed(t *testing.T) {
	ct := newCountingTour(t)
	start := time.Now()
	ct.run(context.Background(), "https://www.mysatin.com/models/Bex-White", scraper.ListOpts{Delay: 300 * time.Millisecond})
	if wait := ct.times[0].Sub(start); wait > 150*time.Millisecond {
		t.Errorf("first request came %v after the start, want no wait", wait)
	}
}

func TestListingRequestsTakeOnePacerSlotEach(t *testing.T) {
	const delay = 100 * time.Millisecond
	ct := newCountingTour(t)
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	got := ct.run(ctx, "https://www.mysatin.com/", scraper.ListOpts{Delay: delay})
	if len(got.errs) != 0 || len(ct.times) < 4 {
		t.Fatalf("errs=%v requests=%d", got.errs, len(ct.times))
	}
	for i := 1; i < len(ct.times); i++ {
		if gap := ct.times[i].Sub(ct.times[i-1]); gap > delay*17/10 {
			t.Errorf("requests %d and %d are %v apart, want about %v", i, i+1, gap, delay)
		}
	}
}
