package cherrypimpsutil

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

func dvdListingPage(base string, names ...string) string {
	var sb strings.Builder
	for _, n := range names {
		fmt.Fprintf(&sb, `<div class="item-update no-overlay item-model col"><a href="%s/dvds/%s.html" title="%s">%s</a></div><!--//item-update-->`, base, n, n, n)
	}
	return sb.String()
}

// modeServer serves every URL mode with the same two scenes (a bad date on the
// first), and counts nothing but listing pages: the site gives no detail pages.
func modeServer() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		page := strings.Replace(string(buildTestPage([]int{1, 2}, 1)), "January 1, 2025", "Sept 3, 2025", 1)
		switch {
		case r.URL.Path == "/dvds/dvds.html":
			_, _ = fmt.Fprint(w, dvdListingPage(base, "dvd-a"))
		case strings.Contains(r.URL.Path, "_2_d") || strings.Contains(r.URL.Path, "_3_d"):
			_, _ = fmt.Fprint(w, `<div>empty</div>`)
		default:
			_, _ = fmt.Fprint(w, page)
		}
	}))
}

var allModes = map[string]string{
	"catalogue":   "",
	"series":      "/series/cucked.html",
	"category":    "/categories/blowjob.html",
	"model":       "/models/TestModel.html",
	"dvd":         "/dvds/some-title.html",
	"dvd listing": "/dvds/dvds.html",
}

// With only KnownScenes set, a rerun of every mode sends nothing, says it
// stopped early and reports no date problem for the stored scenes.
func TestKnownScenesAloneStopTheRerun(t *testing.T) {
	ts := modeServer()
	defer ts.Close()
	for name, path := range allModes {
		t.Run(name, func(t *testing.T) {
			first := runScrape(t, ts, ts.URL+path, scraper.ListOpts{})
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				if r.Kind == scraper.KindScene {
					known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
				}
			}
			if len(known) != 2 {
				t.Fatalf("first run emitted %d scenes", len(known))
			}
			scenes, errs, stopped := countKinds(runScrape(t, ts, ts.URL+path, scraper.ListOpts{KnownScenes: known}))
			if scenes != 0 || errs != 0 || !stopped {
				t.Errorf("rerun: scenes %d, errors %d, stopped %v; want 0, 0, true", scenes, errs, stopped)
			}
		})
	}
}

// A page whose cards all lack a trailer ID is not the end of a walk, and not an
// error until three come in a row.
func TestUnusablePagesMidWalkDoNotEndIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		path   string
		bad    map[int]bool
		last   int
		scenes int
		errs   int
	}{
		{"catalogue page 2", "", map[int]bool{2: true}, 3, 2, 0},
		{"series page 1", "/series/cucked.html", map[int]bool{1: true}, 3, 2, 0},
		{"three in a row", "", map[int]bool{2: true, 3: true, 4: true}, 5, 1, 1},
		{"catalogue page 1 stays an error", "", map[int]bool{1: true}, 3, 0, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch p := extractPageNum(r.URL.Path); {
				case tc.bad[p]:
					_, _ = w.Write(unparseableCards(2))
				case p <= tc.last:
					_, _ = w.Write(buildTestPage([]int{p * 10}, 1))
				default:
					_, _ = fmt.Fprint(w, `<div>empty</div>`)
				}
			}))
			defer ts.Close()
			scenes, errs, _ := countKinds(runScrape(t, ts, ts.URL+tc.path, scraper.ListOpts{}))
			if scenes != tc.scenes || errs != tc.errs {
				t.Errorf("scenes %d, errors %d; want %d, %d", scenes, errs, tc.scenes, tc.errs)
			}
		})
	}
}

// A failed DVD-list page truncates the walk: the error comes last and no
// StoppedEarly claims the stored scenes were reached. The walk sends the DVD
// total up front.
func TestDVDListingFailureSendsNoStoppedEarlyAndKeepsTheTotal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "http://" + r.Host
		switch r.URL.Path {
		case "/dvds/dvds.html":
			_, _ = fmt.Fprint(w, `<a href="dvds_page_2.html">2</a>`+dvdListingPage(base, "dvd-a"))
		case "/dvds/dvd-a.html":
			_, _ = w.Write(buildTestPage([]int{100, 200}, 1))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	rs := runScrape(t, ts, ts.URL+"/dvds/dvds.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: testCfg.ID, ID: "100"}: true},
	})
	var total int
	for _, r := range rs {
		if r.Kind == scraper.KindTotal {
			total = r.Total
		}
	}
	scenes, errs, stopped := countKinds(rs)
	if scenes != 1 || errs != 1 || stopped {
		t.Errorf("scenes %d, errors %d, stopped %v; want 1, 1, false", scenes, errs, stopped)
	}
	if total != 2 {
		t.Errorf("progress total = %d, want 2 (cards per DVD times DVDs)", total)
	}
}

// The DVD index request and the first DVD page are one slot apart, each of the
// run's requests takes exactly one slot, and the first is not delayed.
func TestDVDListingRequestsAreOneSlotApart(t *testing.T) {
	const delay = 80 * time.Millisecond
	var mu sync.Mutex
	var times []time.Time
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		base := "http://" + r.Host
		if r.URL.Path == "/dvds/dvds.html" {
			_, _ = fmt.Fprint(w, dvdListingPage(base, "dvd-a"))
			return
		}
		_, _ = w.Write(buildTestPage([]int{100, 200}, 1))
	}))
	defer ts.Close()
	cfg := testCfg
	cfg.SiteBase = ts.URL
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, _ := New(cfg).ListScenes(ctx, ts.URL+"/dvds/dvds.html", scraper.ListOpts{Delay: delay})
	for range ch {
	}
	mu.Lock()
	defer mu.Unlock()
	if len(times) != 2 {
		t.Fatalf("%d requests, want 2", len(times))
	}
	if first := times[0].Sub(start); first > delay/2 {
		t.Errorf("first request waited %v", first)
	}
	if gap := times[1].Sub(times[0]); gap < delay*3/4 {
		t.Errorf("DVD page followed the index by %v, want at least %v", gap, delay)
	}
}
