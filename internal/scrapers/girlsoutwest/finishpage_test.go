package girlsoutwest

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

func collect(t *testing.T, s *Scraper, u string, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, u, opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

func count(rs []scraper.SceneResult, k scraper.ResultKind) int {
	n := 0
	for _, r := range rs {
		if r.Kind == k {
			n++
		}
	}
	return n
}

func three() string {
	var b strings.Builder
	b.WriteString(`<html><body>`)
	for _, n := range []string{"One", "Two", "Three"} {
		b.WriteString(makeSceneEntry(n, n, "Ava", "10:00", "Jan 1, 2026", "7.50", "/t.jpg"))
	}
	return b.String() + `</body></html>`
}

func TestListingKnownMidPageFinishesPage(t *testing.T) {
	var details atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/categories/Movies.html":
			_, _ = fmt.Fprint(w, three())
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			details.Add(1)
			_, _ = fmt.Fprint(w, `<html></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL

	res := collect(t, s, ts.URL+"/", scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"Two": true}})
	if n := count(res, scraper.KindScene); n != 2 {
		t.Errorf("got %d scenes, want 2", n)
	}
	if count(res, scraper.KindStoppedEarly) != 1 {
		t.Error("expected StoppedEarly")
	}
	if details.Load() != 2 {
		t.Errorf("%d detail requests, want 2", details.Load())
	}
}

func TestListingFailedDetailKeepsScene(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/Movies.html":
			_, _ = fmt.Fprint(w, three())
		case "/trailers/Two.html":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = fmt.Fprint(w, `<html></html>`)
		}
	}))
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL

	res := collect(t, s, ts.URL+"/", scraper.ListOpts{Workers: 1})
	marked := 0
	for _, r := range res {
		if r.Kind == scraper.KindScene && r.Scene.DetailMissing && r.Err != nil && r.Scene.Title == "Two" {
			marked++
		}
	}
	if count(res, scraper.KindScene) != 3 || marked != 1 || count(res, scraper.KindError) != 0 {
		t.Errorf("scenes = %d marked = %d, want 3 and 1", count(res, scraper.KindScene), marked)
	}
}

func modelServer(sets func(page string) (int, string)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models/M.html":
			_, _ = fmt.Fprint(w, `<div class="bioInfo"><h1>M</h1></div><a href="sets.php?id=5&page=2"></a>`+
				makeSceneEntry("A", "A", "M", "1:00", "Jan 1, 2026", "5", "/t.jpg")+
				makeSceneEntry("B", "B", "M", "1:00", "Jan 1, 2026", "5", "/t.jpg"))
		case "/sets.php":
			code, body := sets(r.URL.Query().Get("page"))
			w.WriteHeader(code)
			_, _ = fmt.Fprint(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
}

func TestModelKnownMidListSkipsOnlyThatScene(t *testing.T) {
	ts := modelServer(func(string) (int, string) { return 200, `<html></html>` })
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL

	res := collect(t, s, ts.URL+"/models/M.html", scraper.ListOpts{KnownIDs: map[string]bool{"A": true}})
	if count(res, scraper.KindScene) != 1 || count(res, scraper.KindStoppedEarly) != 1 {
		t.Errorf("scenes = %d stopped = %d, want 1 and 1", count(res, scraper.KindScene), count(res, scraper.KindStoppedEarly))
	}
}

func TestModelLateListingFailureKeepsCollectedScenes(t *testing.T) {
	ts := modelServer(func(string) (int, string) { return 500, `x` })
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL

	res := collect(t, s, ts.URL+"/models/M.html", scraper.ListOpts{})
	if count(res, scraper.KindScene) != 2 || count(res, scraper.KindError) != 1 {
		t.Errorf("scenes = %d errors = %d, want 2 and 1", count(res, scraper.KindScene), count(res, scraper.KindError))
	}
}

func TestModelClampedSetsPageDoesNotLoop(t *testing.T) {
	var hits atomic.Int32
	ts := modelServer(func(string) (int, string) {
		hits.Add(1)
		return 200, makeSceneEntry("A", "A", "M", "1:00", "Jan 1, 2026", "5", "/t.jpg")
	})
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL

	res := collect(t, s, ts.URL+"/models/M.html", scraper.ListOpts{})
	if count(res, scraper.KindScene) != 2 || hits.Load() != 1 {
		t.Errorf("scenes = %d sets requests = %d, want 2 and 1", count(res, scraper.KindScene), hits.Load())
	}
}

func TestEmptyCatalogueFirstPageIsParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL
	res := collect(t, s, ts.URL+"/", scraper.ListOpts{})
	if count(res, scraper.KindError) != 1 || count(res, scraper.KindScene) != 0 {
		t.Errorf("results = %+v", res)
	}
}

func TestModelFirstRequestTakesPacerSlot(t *testing.T) {
	var first atomic.Int64
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		first.CompareAndSwap(0, time.Now().UnixNano())
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL

	const delay = 300 * time.Millisecond
	p := scraper.NewPacer(delay)
	ctx := scraper.WithPacer(context.Background(), p)
	p.Wait(ctx) // an earlier request of the run
	start := time.Now()
	ch, _ := s.ListScenes(ctx, ts.URL+"/models/M.html", scraper.ListOpts{Delay: delay})
	for range ch {
	}
	if got := time.Duration(first.Load() - start.UnixNano()); got < delay*2/3 {
		t.Errorf("model page requested %v after the previous request, want about %v", got, delay)
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	var details atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/categories/Movies.html":
			_, _ = fmt.Fprint(w, three())
		case r.URL.Path == "/models/M.html":
			_, _ = fmt.Fprint(w, three())
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			details.Add(1)
			_, _ = fmt.Fprint(w, `<html></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	s := New()
	s.Client, s.base = ts.Client(), ts.URL
	for _, path := range []string{"/", "/models/M.html"} {
		known := map[scraper.SceneKey]bool{}
		for _, r := range collect(t, s, ts.URL+path, scraper.ListOpts{}) {
			if r.Kind == scraper.KindScene {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
		}
		if len(known) != 3 {
			t.Fatalf("%s: first run emitted %d scenes", path, len(known))
		}
		details.Store(0)
		res := collect(t, s, ts.URL+path, scraper.ListOpts{KnownScenes: known})
		if count(res, scraper.KindScene) != 0 || count(res, scraper.KindStoppedEarly) != 1 || details.Load() != 0 {
			t.Errorf("%s: results = %+v details = %d", path, res, details.Load())
		}
	}
}
