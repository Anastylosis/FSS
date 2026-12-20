package wputil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const poolSite = "poolsite"

// poolServer serves a sitemap of the given slugs and counts page hits per
// slug. Slugs in failing answer 500.
func poolServer(t *testing.T, slugs []string, failing map[string]bool) (*httptest.Server, func(string) int) {
	t.Helper()
	var mu sync.Mutex
	hits := map[string]int{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			_, _ = fmt.Fprint(w, `<urlset>`)
			for _, s := range slugs {
				_, _ = fmt.Fprintf(w, `<url><loc>%s/%s/</loc></url>`, srv.URL, s)
			}
			_, _ = fmt.Fprint(w, `</urlset>`)
			return
		}
		slug := SlugFromURL(r.URL.Path)
		mu.Lock()
		hits[slug]++
		mu.Unlock()
		if failing[slug] {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, "<html>"+slug+"</html>")
	}))
	t.Cleanup(srv.Close)
	return srv, func(s string) int { mu.Lock(); defer mu.Unlock(); return hits[s] }
}

func poolParse(studioURL, pageURL string, body []byte, now time.Time) (models.Scene, bool, error) {
	return models.Scene{ID: SlugFromURL(pageURL), SiteID: poolSite, Title: string(body), URL: pageURL, StudioURL: studioURL, ScrapedAt: now}, false, nil
}

func collect(ch <-chan scraper.SceneResult) (scenes []models.Scene, results []scraper.SceneResult) {
	for r := range ch {
		results = append(results, r)
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r.Scene)
		}
	}
	return
}

func runPool(ctx context.Context, srv *httptest.Server, opts scraper.ListOpts, byID bool, parse PageParser) <-chan scraper.SceneResult {
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		client := httpx.NewClient(5 * time.Second)
		if byID {
			RunWorkerPoolByID(ctx, client, nil, []string{srv.URL + "/sitemap.xml"}, srv.URL, opts, poolSite, SlugFromURL, parse, out)
			return
		}
		RunWorkerPool(ctx, client, nil, []string{srv.URL + "/sitemap.xml"}, srv.URL, opts, parse, out)
	}()
	return out
}

func hasKind(rs []scraper.SceneResult, k scraper.ResultKind) bool {
	for _, r := range rs {
		if r.Kind == k {
			return true
		}
	}
	return false
}

func TestPoolByIDSkipsKnownBeforeFetch(t *testing.T) {
	srv, hits := poolServer(t, []string{"a", "b", "c"}, nil)
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: poolSite, ID: "b"}: true}}
	scenes, rs := collect(runPool(context.Background(), srv, opts, true, poolParse))
	if hits("b") != 0 {
		t.Errorf("known scene's page fetched %d times", hits("b"))
	}
	if len(scenes) != 2 {
		t.Errorf("got %d scenes, want the 2 unknown ones", len(scenes))
	}
	if !hasKind(rs, scraper.KindStoppedEarly) {
		t.Error("no StoppedEarly after skipping a known scene")
	}
}

func TestPoolKnownLookupUsesSceneSiteID(t *testing.T) {
	srv, _ := poolServer(t, []string{"a", "b"}, nil)
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: poolSite, ID: "a"}: true}}
	scenes, _ := collect(runPool(context.Background(), srv, opts, false, poolParse))
	if len(scenes) != 1 || scenes[0].ID != "b" {
		t.Errorf("scenes = %+v, want only b", scenes)
	}
}

func TestPoolByIDFailedPageIsAnErrorNotAScene(t *testing.T) {
	srv, _ := poolServer(t, []string{"a", "bad"}, map[string]bool{"bad": true})
	scenes, rs := collect(runPool(context.Background(), srv, scraper.ListOpts{}, true, poolParse))
	if len(scenes) != 1 || scenes[0].ID != "a" {
		t.Fatalf("scenes = %+v, want only a", scenes)
	}
	if !hasKind(rs, scraper.KindError) {
		t.Error("failed page sent no error")
	}
}

func TestPoolByIDKnownScenesRoundTrip(t *testing.T) {
	srv, hits := poolServer(t, []string{"a", "b"}, nil)
	first, _ := collect(runPool(context.Background(), srv, scraper.ListOpts{}, true, poolParse))
	known := map[scraper.SceneKey]bool{}
	for _, sc := range first {
		known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
	}
	a, b := hits("a"), hits("b")
	scenes, rs := collect(runPool(context.Background(), srv, scraper.ListOpts{KnownScenes: known}, true, poolParse))
	if len(scenes) != 0 || !hasKind(rs, scraper.KindStoppedEarly) {
		t.Errorf("second run: %d scenes, results %v", len(scenes), rs)
	}
	if hits("a") != a || hits("b") != b {
		t.Error("known pages were fetched again")
	}
}

func TestPoolWithoutIDReportsFailedPage(t *testing.T) {
	srv, _ := poolServer(t, []string{"a", "bad"}, map[string]bool{"bad": true})
	scenes, rs := collect(runPool(context.Background(), srv, scraper.ListOpts{}, false, poolParse))
	if len(scenes) != 1 || !hasKind(rs, scraper.KindError) {
		t.Errorf("want 1 scene and an error, got %d scenes, results %v", len(scenes), rs)
	}
}

func TestPoolParsePanicIsAnError(t *testing.T) {
	srv, _ := poolServer(t, []string{"a", "boom"}, nil)
	parse := func(studioURL, pageURL string, body []byte, now time.Time) (models.Scene, bool, error) {
		if SlugFromURL(pageURL) == "boom" {
			panic("bad page")
		}
		return poolParse(studioURL, pageURL, body, now)
	}
	scenes, rs := collect(runPool(context.Background(), srv, scraper.ListOpts{Workers: 1}, false, parse))
	if len(scenes) != 1 || !hasKind(rs, scraper.KindError) {
		t.Errorf("want 1 scene and an error, got %d scenes", len(scenes))
	}
}

func TestPoolHonoursWorkersOption(t *testing.T) {
	var cur, peak atomic.Int32
	parse := func(studioURL, pageURL string, body []byte, now time.Time) (models.Scene, bool, error) {
		n := cur.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		cur.Add(-1)
		return poolParse(studioURL, pageURL, body, now)
	}
	srv, _ := poolServer(t, []string{"a", "b", "c", "d"}, nil)
	collect(runPool(context.Background(), srv, scraper.ListOpts{Workers: 1}, false, parse))
	if peak.Load() != 1 {
		t.Errorf("peak concurrency %d with Workers=1", peak.Load())
	}
}

func TestPoolPacesSitemapRequests(t *testing.T) {
	srv, _ := poolServer(t, nil, nil)
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		RunWorkerPool(context.Background(), httpx.NewClient(5*time.Second), nil,
			[]string{srv.URL + "/sitemap.xml", srv.URL + "/sitemap.xml", srv.URL + "/sitemap.xml"},
			srv.URL, scraper.ListOpts{Delay: 60 * time.Millisecond}, poolParse, out)
	}()
	start := time.Now()
	collect(out)
	// The first fetch is not delayed: two gaps, not three.
	if el := time.Since(start); el < 110*time.Millisecond || el > 170*time.Millisecond {
		t.Errorf("three sitemap fetches took %v, want two delays (about 120ms)", el)
	}
}

func TestFirstSitemapRequestIsNotDelayedWithoutAPacer(t *testing.T) {
	srv, _ := poolServer(t, nil, nil)
	const delay = 400 * time.Millisecond
	start := time.Now()
	collect(runPool(context.Background(), srv, scraper.ListOpts{Delay: delay}, false, poolParse))
	if took := time.Since(start); took > delay/2 {
		t.Errorf("run took %v: the first request waited the delay", took)
	}
}
