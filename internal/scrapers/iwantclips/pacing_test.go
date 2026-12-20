package iwantclips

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

// check wants the first request immediate and every later one at least a slot
// after the previous.
func (l *slotLog) check(t *testing.T, start time.Time, delay time.Duration, want int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(l.times) < want {
		t.Fatalf("only %d requests, want at least %d: %v", len(l.times), want, l.paths)
	}
	if first := l.times[0].Sub(start); first > delay/2 {
		t.Errorf("first request delayed %v", first)
	}
	for i := 1; i < len(l.times); i++ {
		if gap := l.times[i].Sub(l.times[i-1]); gap < delay*9/10 {
			t.Errorf("request %d (%s) followed request %d by %v, want at least one slot (%v)", i, l.paths[i], i-1, gap, delay)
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
