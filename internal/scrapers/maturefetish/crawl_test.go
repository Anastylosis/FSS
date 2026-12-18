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

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var calls atomic.Int32
	ts := updatesServer(t, func(id string) int {
		if id == "2" {
			return http.StatusInternalServerError
		}
		return 200
	}, &calls)
	defer ts.Close()

	res := runUpdates(t, ts, scraper.ListOpts{Workers: 1})
	marked, plain := 0, 0
	for _, r := range res {
		if r.Kind != scraper.KindScene {
			continue
		}
		if r.Scene.DetailMissing && r.Err != nil && r.Scene.ID == "2" && r.Scene.URL != "" {
			marked++
		} else if r.Err == nil {
			plain++
		}
	}
	if marked != 1 || plain != 2 {
		t.Errorf("marked = %d plain = %d, want 1 and 2", marked, plain)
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
