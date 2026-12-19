package digitaljmediautil

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

// A site without a detail step spends pacer slots on listing pages only.
func TestListingOnlySiteTakesNoDetailSlots(t *testing.T) {
	const delay = 150 * time.Millisecond
	srv := cumBuffetServer(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("detail requested: %s", r.URL.Path)
	})
	defer srv.Close()
	s := newCumBuffet(srv.URL)
	s.cfg.detailParse = nil

	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, err := s.ListScenes(ctx, srv.URL, scraper.ListOpts{Delay: delay})
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for r := range ch {
		if r.Kind == scraper.KindScene {
			n++
		}
	}
	// Two listing pages: one wait. Each scene would add another.
	if el := time.Since(start); n != 2 || el > 2*delay {
		t.Errorf("scenes = %d, took %v; want 2 within %v", n, el, 2*delay)
	}
}
