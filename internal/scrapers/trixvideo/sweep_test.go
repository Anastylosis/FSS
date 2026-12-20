package trixvideo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownRoundTripEveryMode(t *testing.T) {
	for _, studio := range []string{
		"https://www.dallasdiamondz.com/tour/",
		"https://www.dallasdiamondz.com/tour/categories/MILF.html",
		"https://www.dallasdiamondz.com/tour/models/Paris.html",
	} {
		t.Run(studio, func(t *testing.T) {
			ts := newTourServer(t, [][]string{{"1", "2"}, {"3"}}, map[string][]string{"1": {"Paris"}, "2": {"Paris"}, "3": {"Paris"}})
			s := newTestScraper(t, ts, "dallasdiamondz")

			ch, _ := s.ListScenes(context.Background(), studio, scraper.ListOpts{Workers: 1})
			first, errs, _ := collectScenes(t, ch)
			if len(first) == 0 || len(errs) != 0 {
				t.Fatalf("first run: scenes=%d errs=%v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, sc := range first {
				known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
			}
			before := ts.detailHits.Load()

			ch, _ = s.ListScenes(context.Background(), studio, scraper.ListOpts{Workers: 1, KnownScenes: known})
			scenes, stopped, nerrs := 0, false, 0
			for r := range ch {
				switch r.Kind {
				case scraper.KindScene:
					scenes++
				case scraper.KindError:
					nerrs++
				case scraper.KindStoppedEarly:
					stopped = true
				}
			}
			if scenes != 0 || nerrs != 0 || !stopped || ts.detailHits.Load() != before {
				t.Errorf("second run: scenes=%d errs=%d stopped=%v new detail requests=%d", scenes, nerrs, stopped, ts.detailHits.Load()-before)
			}
		})
	}
}

// Past the end the CMS clamps to the last page, and a rotating widget makes
// every other clamped page look new. Pages that add no more than a widget's
// worth of sets, three in a row, end the walk long before the page cap.
func TestRotatingWidgetOnAClampedListingEndsEarly(t *testing.T) {
	var listHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/tour/updates/")
		if rest, ok := strings.CutPrefix(name, "page_"); ok {
			listHits.Add(1)
			var n int
			_, _ = fmt.Sscanf(rest, "%d.html", &n)
			id := "2"
			switch {
			case n == 1:
				id = "1"
			case n > 2 && n%2 == 0:
				id = fmt.Sprint(1000 + n)
			}
			_, _ = fmt.Fprintf(w, `<div class="update_details" data-setid="%s"><a href="/tour/updates/set%s.html">Card %s</a></div>`, id, id, id)
			return
		}
		_, _ = fmt.Fprint(w, `<div class="update_block"><span class="update_title">Detail</span></div>`)
	}))
	defer srv.Close()
	s := New(siteByID(t, "dallasdiamondz"))
	s.Client = srv.Client()
	s.baseOverride = srv.URL

	ch, _ := s.ListScenes(context.Background(), "https://www.dallasdiamondz.com/tour/", scraper.ListOpts{Workers: 4})
	scenes, errs, _ := collectScenes(t, ch)
	if len(errs) != 0 {
		t.Errorf("errors = %v, want a quiet end", errs)
	}
	if len(scenes) < 2 {
		t.Errorf("scenes = %d, want at least the 2 real sets", len(scenes))
	}
	if got := listHits.Load(); got > 10 {
		t.Errorf("listing requests = %d, want the walk to end within a few clamped pages", got)
	}
	if len(scenes) > 4 {
		t.Errorf("scenes = %d: widget cards of the clamped pages were emitted", len(scenes))
	}
}

// A listing that really runs past the cap and never clamps is cut short, which
// must be an error even when an early page repeated once.
func TestListingLongerThanTheCapIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/tour/updates/")
		if rest, ok := strings.CutPrefix(name, "page_"); ok {
			var n int
			_, _ = fmt.Sscanf(rest, "%d.html", &n)
			if n == 3 {
				n = 2 // one early repeat
			}
			for i := range 5 {
				id := n*10 + i
				_, _ = fmt.Fprintf(w, `<div class="update_details" data-setid="%d"><a href="/tour/updates/set%d.html">Card %d</a></div>`, id, id, id)
			}
			return
		}
		_, _ = fmt.Fprint(w, `<div class="update_block"><span class="update_title">Detail</span></div>`)
	}))
	defer srv.Close()
	s := New(siteByID(t, "dallasdiamondz"))
	s.Client = srv.Client()
	s.baseOverride = srv.URL

	ch, _ := s.ListScenes(context.Background(), "https://www.dallasdiamondz.com/tour/", scraper.ListOpts{Workers: 4})
	_, errs, _ := collectScenes(t, ch)
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "page cap") {
		t.Errorf("errs = %v, want one page-cap error", errs)
	}
}
