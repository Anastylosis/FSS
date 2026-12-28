package kvssitemaputil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func TestSitemapPage1TakesAPacerSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		if r.URL.Query().Get("from_links_videos") == "1" {
			_, _ = fmt.Fprint(w, fullSitemap())
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	cfg := testConfig(srv.URL)
	cfg.PerformerRe = regexp.MustCompile(`(?s)NOMATCH(.*?)NOMATCH`)
	cfg.TagRe = nil
	s := New(cfg)
	s.Client = srv.Client()
	known := map[string]bool{}
	for i := 1; i <= sitemapPageSize; i++ {
		known[strconv.Itoa(i)] = true
	}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))

	start := time.Now()
	ch, _ := s.ListScenes(ctx, srv.URL, scraper.ListOpts{KnownIDs: known, Delay: delay})
	for range ch {
	}
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 {
		t.Fatalf("%d requests, want sitemap pages 1 and 2", len(times))
	}
	if first := times[0].Sub(start); first >= delay {
		t.Errorf("first request waited %v", first)
	}
	if at := times[1].Sub(start); at < delay*9/10 {
		t.Errorf("sitemap page 2 came %v after the start, want at least %v", at, delay)
	}
}
