package groobyutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

const comingSoonCard = `<div class="sexyvideo"><img id="set-target-%d" class="mainThumb" src="/x.jpg"><div class="comingsoon">Coming Soon!</div></div>`

func drainResults(ch <-chan scraper.SceneResult) (ids []string, stopped bool, errs []error) {
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	return
}

func TestModelPageKnownSceneFinishesPage(t *testing.T) {
	ts := newTestServer([][]int{{1, 2, 3, 4}})
	defer ts.Close()

	ch, _ := testScraper(ts).ListScenes(context.Background(), ts.URL+"/tour/models/X.html", scraper.ListOpts{
		KnownIDs: map[string]bool{"2": true},
	})
	ids, stopped, errs := drainResults(ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if got := strings.Join(ids, ","); got != "1,3,4" {
		t.Errorf("scenes = %s, want 1,3,4 (known skipped, page finished)", got)
	}
	if !stopped {
		t.Error("expected StoppedEarly")
	}
}

func TestModelPageKnownByStoredSiteID(t *testing.T) {
	ts := newTestServer([][]int{{1, 2}})
	defer ts.Close()

	ch, _ := testScraper(ts).ListScenes(context.Background(), ts.URL+"/tour/models/X.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "testsite", ID: "1"}: true},
	})
	ids, stopped, _ := drainResults(ch)
	if got := strings.Join(ids, ","); got != "2" || !stopped {
		t.Errorf("scenes = %s stopped = %v, want 2 and stopped", got, stopped)
	}
}

func TestListingWalksPastComingSoonOnlyPage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch extractPageNum(r.URL.Path) {
		case 1:
			_, _ = fmt.Fprintf(w, `<a href="movies_2_d.html">2</a>`+comingSoonCard+comingSoonCard, 90, 91)
		case 2:
			_, _ = w.Write(buildTestPage([]int{5, 6}, 2))
		default:
			_, _ = fmt.Fprint(w, `<div>empty</div>`)
		}
	}))
	defer ts.Close()

	ch, _ := testScraper(ts).ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Delay: time.Millisecond})
	ids, _, errs := drainResults(ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if got := strings.Join(ids, ","); got != "5,6" {
		t.Errorf("scenes = %q, want 5,6", got)
	}
}

func TestListingClampedComingSoonPageEnds(t *testing.T) {
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = fmt.Fprintf(w, comingSoonCard, 90)
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, _ := testScraper(ts).ListScenes(ctx, ts.URL+"/tour/", scraper.ListOpts{Delay: time.Millisecond})
	drainResults(ch)
	if n := hits.Load(); n > 10 {
		t.Errorf("walk made %d requests, want it to stop after a few", n)
	}
}

func TestEmptyFirstListingPageIsAnError(t *testing.T) {
	ts := newTestServer(nil)
	defer ts.Close()

	ch, _ := testScraper(ts).ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Delay: time.Millisecond})
	ids, _, errs := drainResults(ch)
	if len(ids) != 0 || len(errs) != 1 {
		t.Fatalf("scenes = %v errors = %v, want one parse error", ids, errs)
	}
}

func TestEmptyModelPageIsNotAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<div>no scenes</div>`)
	}))
	defer ts.Close()

	ch, _ := testScraper(ts).ListScenes(context.Background(), ts.URL+"/tour/models/X.html", scraper.ListOpts{})
	if ids, _, errs := drainResults(ch); len(ids) != 0 || len(errs) != 0 {
		t.Errorf("scenes = %v errors = %v, want none", ids, errs)
	}
}
