package iwantclips

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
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

// The store-page request that yields the Typesense key and the first search
// page are one pacer slot apart.
func TestStorePageRequestTakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	var log slotLog
	var ts *httptest.Server
	ts = httptest.NewServer(log.wrap(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/collections/") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(makeTSResponse([]iwcDoc{testDoc("101", 1700002000)}, 1))
			return
		}
		_, _ = w.Write(storeHTML(ts.URL))
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), siteBase: ts.URL, collection: defaultCollection, perPage: 2}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, err := s.ListScenes(ctx, ts.URL+"/store/327/Diane-Andrews", scraper.ListOpts{Delay: delay})
	if err != nil {
		t.Fatal(err)
	}
	for range ch {
	}
	log.check(t, start, delay, 2)
}

// Every request, the key refresh after a 401 and the redirect a www. store
// URL gets included, takes a slot of the run's pacer, so a marketplace run's
// creators never go out back to back.
func TestEveryRequestTakesAPacerSlot(t *testing.T) {
	var hits testutil.RequestCounter
	var mu sync.Mutex
	searches := 0
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Hit()
		// Stands in for www.iwantclips.com, which answers 301 to the bare host.
		if rest, ok := strings.CutPrefix(r.URL.Path, "/www"); ok {
			http.Redirect(w, r, rest, http.StatusMovedPermanently)
			return
		}
		if strings.Contains(r.URL.Path, "/collections/") {
			mu.Lock()
			searches++
			n := searches
			mu.Unlock()
			if n == 2 {
				http.Error(w, "expired", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(makeTSResponse([]iwcDoc{testDoc("101", 1700002000)}, 1))
			return
		}
		_, _ = w.Write(storeHTML(ts.URL))
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), siteBase: ts.URL, collection: defaultCollection, perPage: 2}
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		for _, u := range []string{ts.URL + "/store/1/one", ts.URL + "/store/2/two", ts.URL + "/www/store/3/three"} {
			ch, err := s.ListScenes(ctx, u, scraper.ListOpts{Delay: 150 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			if errs := testutil.Drain(ch); len(errs) > 0 {
				t.Fatal(errs)
			}
		}
	})
	if hits.Count() != 9 {
		t.Errorf("requests = %d, want 9 (the second creator refreshes its key once, the third is redirected)", hits.Count())
	}
}
