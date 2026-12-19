package tainster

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

func TestEveryRequestTakesOnePacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	var mu sync.Mutex
	var times []time.Time
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		switch {
		case strings.HasPrefix(r.URL.Path, "/channel/"):
			_, _ = fmt.Fprint(w, subChannelHTML)
		case strings.Contains(r.URL.Path, "/movie/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, listingHTML)
		}
	}))
	defer ts.Close()
	s := New()
	s.Client = ts.Client()
	s.baseURL = ts.URL
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))

	start := time.Now()
	ch, _ := s.ListScenes(ctx, "https://www.sinx.com/channel/Series/all", scraper.ListOpts{Delay: delay, Workers: 2})
	for range ch {
	}
	mu.Lock()
	defer mu.Unlock()
	if len(times) < 4 {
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
}
