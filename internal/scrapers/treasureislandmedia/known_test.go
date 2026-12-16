package treasureislandmedia

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// runKnown walks a two-scene page 1 (timfuck/1277836, timsuck/998877) and an
// empty page 2, and returns the scenes sent as "site/id", whether the walk
// stopped early and whether page 2 was fetched.
func runKnown(t *testing.T, opts scraper.ListOpts) ([]string, bool, bool) {
	t.Helper()
	orig := baseURL
	defer func() { baseURL = orig }()
	var page2 atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/scenes":
			if r.URL.Query().Get("page") == "1" {
				_, _ = fmt.Fprint(w, listingHTML())
			} else {
				page2.Store(true)
				_, _ = fmt.Fprint(w, emptyListingHTML())
			}
		case "/scenes/jeff-carvalho-avatar":
			_, _ = fmt.Fprint(w, detailHTML("TIMFUCK", "jeff-carvalho-avatar", "New", "1277836", "2026-06-20T07:00:00.000Z", "x"))
		case "/scenes/the-cum-union":
			_, _ = fmt.Fprint(w, detailHTML("TIMSUCK", "the-cum-union", "Stored", "998877", "2026-05-01T07:00:00.000Z", "x"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	baseURL = ts.URL
	ch, err := (&Scraper{Client: ts.Client()}).ListScenes(context.Background(), "studioURL", opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	stopped := false
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			got = append(got, r.Scene.SiteID+"/"+r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	return got, stopped, page2.Load()
}

func TestKnownScenesMatchOnSite(t *testing.T) {
	// What fss passes when every stored scene is on timsuck, one of them
	// sharing its ID with the new timfuck scene.
	got, stopped, page2 := runKnown(t, scraper.ListOpts{
		KnownIDs: map[string]bool{"1277836": true, "998877": true},
		KnownScenes: map[scraper.SceneKey]bool{
			{SiteID: "timsuck", ID: "1277836"}: true,
			{SiteID: "timsuck", ID: "998877"}:  true,
		},
	})
	if len(got) != 1 || got[0] != "timfuck/1277836" {
		t.Errorf("scenes = %v, want only timfuck/1277836", got)
	}
	if !stopped {
		t.Error("skipping a stored scene must send StoppedEarly")
	}
	if page2 {
		t.Error("the walk went on past the page holding a stored scene")
	}
}

func TestKnownScenesNoNews(t *testing.T) {
	got, stopped, page2 := runKnown(t, scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{
		{SiteID: "timfuck", ID: "1277836"}: true,
		{SiteID: "timsuck", ID: "998877"}:  true,
	}})
	if len(got) != 0 || !stopped || page2 {
		t.Errorf("scenes = %v, stopped = %v, page 2 fetched = %v; want none, true, false", got, stopped, page2)
	}
}

func TestKnownScenesMidPageKeepsNewOnes(t *testing.T) {
	// Page order [known, new, known]: the listing has only two scenes, so the
	// known pair brackets the new one via a three-card page.
	orig := baseURL
	defer func() { baseURL = orig }()
	var page2 atomic.Bool
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/scenes":
			if r.URL.Query().Get("page") == "1" {
				_, _ = fmt.Fprint(w, `<html><body><div class="view-content">
<a href="/scenes/a">a</a><a href="/scenes/b">b</a><a href="/scenes/c">c</a></div></body></html>`)
			} else {
				page2.Store(true)
				_, _ = fmt.Fprint(w, listingHTML())
			}
		case "/scenes/a":
			_, _ = fmt.Fprint(w, detailHTML("TIMFUCK", "a", "A", "1", "2026-06-20T07:00:00.000Z", "x"))
		case "/scenes/b":
			_, _ = fmt.Fprint(w, detailHTML("TIMFUCK", "b", "B", "2", "2026-06-21T07:00:00.000Z", "x"))
		case "/scenes/c":
			_, _ = fmt.Fprint(w, detailHTML("TIMFUCK", "c", "C", "3", "2026-06-22T07:00:00.000Z", "x"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	baseURL = ts.URL
	ch, err := (&Scraper{Client: ts.Client()}).ListScenes(context.Background(), "studioURL", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "timfuck", ID: "1"}: true, {SiteID: "timfuck", ID: "3"}: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	stops := 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			got = append(got, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stops++
		}
	}
	if len(got) != 1 || got[0] != "2" || stops != 1 || page2.Load() {
		t.Errorf("scenes = %v, stops = %d, page 2 fetched = %v; want [2], 1, false", got, stops, page2.Load())
	}
}
