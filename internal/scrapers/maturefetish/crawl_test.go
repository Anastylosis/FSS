package maturefetish

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func updatesServer(t *testing.T, detailStatus func(id string) int, detailCalls *atomic.Int32) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/en/update/"):
			detailCalls.Add(1)
			id := strings.TrimPrefix(r.URL.Path, "/en/update/")
			if st := detailStatus(id); st != 200 {
				w.WriteHeader(st)
				return
			}
			_, _ = fmt.Fprint(w, detailHTML)
		case r.URL.Path == "/en/updates/1":
			_, _ = fmt.Fprint(w, `<a href="/en/update/1"></a><a href="/en/update/2"></a><a href="/en/update/3"></a>`)
		default:
			_, _ = fmt.Fprint(w, `<html></html>`)
		}
	}))
}

func runUpdates(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	s := &Scraper{client: ts.Client(), base: ts.URL}
	out := make(chan scraper.SceneResult)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	go func() {
		defer close(out)
		s.runPaginated(ctx, ts.URL+"/en/updates", opts, out, func(p int) string {
			return fmt.Sprintf("%s/en/updates/%d", ts.URL, p)
		})
	}()
	var all []scraper.SceneResult
	for r := range out {
		all = append(all, r)
	}
	return all
}

func TestKnownMidPageSkipsOnlyThatScene(t *testing.T) {
	var calls atomic.Int32
	ts := updatesServer(t, func(string) int { return 200 }, &calls)
	defer ts.Close()

	res := runUpdates(t, ts, scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"2": true}})
	scenes, stopped := 0, false
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if scenes != 2 || !stopped {
		t.Errorf("scenes = %d stopped = %v, want 2 and true (page finished past the known scene)", scenes, stopped)
	}
	if calls.Load() != 2 {
		t.Errorf("%d detail requests, want 2 (none for the known scene)", calls.Load())
	}
}

func TestFailedDetailSendsOnlyAnError(t *testing.T) {
	var calls atomic.Int32
	ts := updatesServer(t, func(id string) int {
		if id == "2" {
			return http.StatusInternalServerError
		}
		return 200
	}, &calls)
	defer ts.Close()

	scenes, errs := 0, 0
	for _, r := range runUpdates(t, ts, scraper.ListOpts{Workers: 1}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.ID == "2" || r.Scene.Title == "" {
				t.Errorf("scene %s stored without a title", r.Scene.ID)
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 2 || errs != 1 {
		t.Errorf("scenes = %d errors = %d, want 2 and 1", scenes, errs)
	}
}

func TestEmptyFirstPageOfCatalogueIsParseError(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer ts.Close()
	errs := 0
	for _, r := range runUpdates(t, ts, scraper.ListOpts{}) {
		if r.Kind == scraper.KindError {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}

func TestEmptyNicheAndModelStayQuiet(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}
	for _, u := range []string{ts.URL + "/en/niche/5/1/x", ts.URL + "/en/model/7/1/x"} {
		res, _ := s.ListScenes(context.Background(), u, scraper.ListOpts{})
		for r := range res {
			t.Errorf("%s: unexpected result %+v", u, r)
		}
	}
}

func TestKnownScenesRoundTripEveryMode(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/en/update/") {
			calls.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/1") || strings.HasSuffix(r.URL.Path, "/1/x") {
			_, _ = fmt.Fprint(w, `<a href="/en/update/1"></a><a href="/en/update/2"></a>`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}
	collect := func(u string, opts scraper.ListOpts) (scenes int, stopped bool, known map[scraper.SceneKey]bool) {
		known = map[scraper.SceneKey]bool{}
		res, _ := s.ListScenes(context.Background(), u, opts)
		for r := range res {
			switch r.Kind {
			case scraper.KindScene:
				scenes++
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			case scraper.KindStoppedEarly:
				stopped = true
			}
		}
		return scenes, stopped, known
	}
	for _, path := range []string{"/en/updates", "/en/niche/5/1/x", "/en/model/7/1/x"} {
		n, _, known := collect(ts.URL+path, scraper.ListOpts{})
		if n != 2 {
			t.Fatalf("%s: first run emitted %d scenes", path, n)
		}
		calls.Store(0)
		n, stopped, _ := collect(ts.URL+path, scraper.ListOpts{KnownScenes: known})
		if n != 0 || !stopped || calls.Load() != 0 {
			t.Errorf("%s: scenes=%d stopped=%v details=%d", path, n, stopped, calls.Load())
		}
	}
}

func TestModelKnownMidListSkipsOnlyThatScene(t *testing.T) {
	var calls atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/en/update/"):
			calls.Add(1)
			_, _ = fmt.Fprint(w, detailHTML)
		case r.URL.Path == "/en/model/7/1/x":
			_, _ = fmt.Fprint(w, `<a href="/en/update/1"></a><a href="/en/update/2"></a><a href="/en/update/3"></a>`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	u := ts.URL + "/en/model/7/1/x"
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.runIDList(context.Background(), u, u, scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"1": true}}, out)
	}()
	scenes, stopped := testutil.CollectScenesWithStop(t, out)
	if len(scenes) != 2 || !stopped {
		t.Errorf("scenes = %d stopped = %v, want 2 and true", len(scenes), stopped)
	}
	if calls.Load() != 2 {
		t.Errorf("%d detail requests, want 2", calls.Load())
	}
}

func TestListingSendsPagerTotal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/en/updates/1" {
			_, _ = fmt.Fprint(w, `<a href="/en/update/1"></a><a href="/en/update/2"></a><a href="/en/update/3"></a><a href="/en/updates/2">2</a><a href="/en/updates/4">4</a>`)
			return
		}
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer ts.Close()

	var totals []int
	for _, r := range runUpdates(t, ts, scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"1": true}}) {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// Pager's last page (4) times the 3 cards on page 1.
	if len(totals) != 1 || totals[0] != 12 {
		t.Errorf("totals = %v, want [12]", totals)
	}
}
