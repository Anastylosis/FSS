package maturenl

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

func TestKnownCardFirstOnPageStillFinishesPage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	s := &Scraper{client: ts.Client()}
	out := make(chan scraper.SceneResult)
	opts := scraper.ListOpts{KnownIDs: map[string]bool{"14672": true}}
	go func() {
		defer close(out)
		s.runPaginated(ctx, ts.URL+"/en/updates", opts, out, func(page int) string {
			return fmt.Sprintf("%s/en/updates/%d", ts.URL, page)
		})
	}()

	scenes, stopped := testutil.CollectScenesWithStop(t, out)
	if len(scenes) != 1 || scenes[0].ID != "14500" {
		t.Fatalf("got %d scenes, want the unknown 14500 after the known card", len(scenes))
	}
	if !stopped {
		t.Error("expected StoppedEarly")
	}
}

func TestFailedDetailOfTitlelessCardSendsOnlyAnError(t *testing.T) {
	list := strings.Replace(listingHTML, `<a href="/en/update/14672/a-pussy-licking-affair">A pussy licking affair</a>`, "", 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/en/update/"):
			w.WriteHeader(http.StatusInternalServerError)
		case r.URL.Path == "/en/updates/1":
			_, _ = fmt.Fprint(w, list)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	old := siteBase
	siteBase = ts.URL
	defer func() { siteBase = old }()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	s := &Scraper{client: ts.Client()}
	out := make(chan scraper.SceneResult)
	go func() {
		defer close(out)
		s.runPaginated(ctx, ts.URL+"/en/updates", scraper.ListOpts{}, out, func(page int) string {
			return fmt.Sprintf("%s/en/updates/%d", ts.URL, page)
		})
	}()

	var errs, plain int
	for res := range out {
		switch {
		case res.Kind == scraper.KindError:
			errs++
		case res.Kind == scraper.KindScene && res.Scene.ID == "14672":
			t.Errorf("title-less scene 14672 was stored")
		case res.Kind == scraper.KindScene && res.Err == nil:
			plain++
		}
	}
	if errs != 1 || plain != 1 {
		t.Errorf("errors = %d, plain = %d, want 1 and 1", errs, plain)
	}
}

func TestModelKnownScenesAreSkippedNotStoppedAt(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/en/model/") {
			_, _ = fmt.Fprint(w, `<a href="/en/update/1/a"></a><a href="/en/update/2/b"></a><a href="/en/update/3/c"></a>`)
			return
		}
		_, _ = fmt.Fprintf(w, `<h1>Title %s</h1>`, strings.TrimPrefix(r.URL.Path, "/en/update/"))
	}))
	defer ts.Close()
	old := siteBase
	siteBase = ts.URL
	defer func() { siteBase = old }()

	s := &Scraper{client: ts.Client()}
	out := make(chan scraper.SceneResult)
	opts := scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"1": true}}
	go func() {
		defer close(out)
		s.runModel(context.Background(), ts.URL+"/en/model/9", "9", opts, out)
	}()
	scenes, stopped := testutil.CollectScenesWithStop(t, out)
	if len(scenes) != 2 || !stopped {
		t.Errorf("got %d scenes, stopped=%v, want 2 and true", len(scenes), stopped)
	}
}

func withBase(t *testing.T, ts *httptest.Server) {
	t.Helper()
	old := siteBase
	siteBase = ts.URL
	t.Cleanup(func() { siteBase = old })
}

func listAll(t *testing.T, s *Scraper, u string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs int, stopped bool, total int) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), u, opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped = true
		case scraper.KindTotal:
			total = r.Total
		}
	}
	return scenes, errs, stopped, total
}

func TestEmptyCatalogueFirstPageIsParseErrorOnlyThere(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<html></html>`)
	}))
	defer ts.Close()
	withBase(t, ts)
	s := &Scraper{client: ts.Client()}
	if _, errs, _, _ := listAll(t, s, ts.URL+"/en/updates", scraper.ListOpts{}); errs != 1 {
		t.Errorf("catalogue: errors = %d, want 1", errs)
	}
	if _, errs, _, _ := listAll(t, s, ts.URL+"/en/niche/3/1/x", scraper.ListOpts{}); errs != 0 {
		t.Errorf("niche: errors = %d, want 0", errs)
	}
}

func TestModelFailedDetailSendsOnlyAnErrorAndCountsFreshForProgress(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/en/model/"):
			_, _ = fmt.Fprint(w, `<a href="/en/update/1/a"></a><a href="/en/update/2/b"></a><a href="/en/update/3/c"></a>`)
		case r.URL.Path == "/en/update/3":
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = fmt.Fprintf(w, `<h1>Title %s</h1>`, strings.TrimPrefix(r.URL.Path, "/en/update/"))
		}
	}))
	defer ts.Close()
	withBase(t, ts)
	s := &Scraper{client: ts.Client()}
	scenes, errs, _, total := listAll(t, s, ts.URL+"/en/model/9", scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"1": true}})
	if len(scenes) != 1 || errs != 1 || total != 2 {
		t.Errorf("scenes = %d, errors = %d, progress total = %d, want 1, 1, 2", len(scenes), errs, total)
	}
}

func TestKnownScenesRoundTripEveryMode(t *testing.T) {
	var details atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/en/update/"):
			details.Add(1)
			_, _ = fmt.Fprintf(w, `<h1>Title %s</h1>`, strings.TrimPrefix(r.URL.Path, "/en/update/"))
		case strings.HasPrefix(r.URL.Path, "/en/model/"):
			_, _ = fmt.Fprint(w, `<a href="/en/update/1/a"></a><a href="/en/update/2/b"></a>`)
		case r.URL.Path == "/en/updates/1" || r.URL.Path == "/en/niche/3/1":
			_, _ = fmt.Fprint(w, listingHTML)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ts.Close()
	withBase(t, ts)
	s := &Scraper{client: ts.Client()}
	for _, path := range []string{"/en/updates", "/en/niche/3/1/x", "/en/model/9"} {
		first, _, _, _ := listAll(t, s, ts.URL+path, scraper.ListOpts{})
		known := map[scraper.SceneKey]bool{}
		for _, r := range first {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
		if len(known) == 0 {
			t.Fatalf("%s: first run emitted no scenes", path)
		}
		details.Store(0)
		again, _, stopped, _ := listAll(t, s, ts.URL+path, scraper.ListOpts{KnownScenes: known})
		if len(again) != 0 || !stopped || details.Load() != 0 {
			t.Errorf("%s: scenes = %d stopped = %v detail requests = %d", path, len(again), stopped, details.Load())
		}
	}
}
