package clips4sale

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// Every exchange the site sees takes a slot of the run's pacer, the bare
// studio URL's redirect hop included, so a marketplace run's creators never
// go out back to back.
func TestEveryRequestTakesAPacerSlot(t *testing.T) {
	var hits testutil.RequestCounter
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Hit()
		switch {
		case r.URL.Path == "/studio/2":
			http.Redirect(w, r, "/studio/2/two", http.StatusMovedPermanently)
		case r.URL.Path == "/studio/2/two":
			_, _ = w.Write(pageHTML(nil))
		case strings.Contains(r.URL.Path, "/Page1/"):
			_, _ = w.Write(pageHTML([]c4sClip{{ClipID: "11", Title: "One"}}))
		default:
			_, _ = w.Write(pageHTML(nil))
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), siteBase: ts.URL, pageLimit: defaultPageLimit}
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		for _, u := range []string{"https://www.clips4sale.com/studio/1/one", "https://www.clips4sale.com/studio/2"} {
			ch, err := s.ListScenes(ctx, u, scraper.ListOpts{Delay: 150 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			if errs := testutil.Drain(ch); len(errs) > 0 {
				t.Fatal(errs)
			}
		}
	})
}

// A redirect hop waits for its slot outside the request, so a delay longer
// than the client's timeout never times a hop out.
func TestRedirectSlotIsOutsideTheClientTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/studio/2":
			http.Redirect(w, r, "/studio/2/two", http.StatusMovedPermanently)
		case strings.HasPrefix(r.URL.Path, "/studio/3/old-name/"):
			http.Redirect(w, r, "/studio/3/three", http.StatusMovedPermanently)
		case r.URL.Path == "/studio/2/two", r.URL.Path == "/studio/3/three":
			_, _ = w.Write(pageHTML(nil))
		case strings.Contains(r.URL.Path, "/Page1/"):
			_, _ = w.Write(pageHTML([]c4sClip{{ClipID: "11", Title: "One"}}))
		default:
			_, _ = w.Write(pageHTML(nil))
		}
	}))
	defer ts.Close()

	const delay = 400 * time.Millisecond
	client := ts.Client()
	client.Timeout = 200 * time.Millisecond
	s := &Scraper{client: client, siteBase: ts.URL, pageLimit: defaultPageLimit}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	for _, u := range []string{"https://www.clips4sale.com/studio/2", "https://www.clips4sale.com/studio/3/old-name"} {
		ch, err := s.ListScenes(ctx, u, scraper.ListOpts{Delay: delay})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for r := range ch {
			if r.Err != nil {
				t.Errorf("%s: %v", u, r.Err)
			} else if r.Kind == scraper.KindScene {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%s: %d scenes, want 1", u, n)
		}
	}
}
