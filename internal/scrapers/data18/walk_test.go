package data18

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

func cardsHTML(ids ...int) string {
	var b strings.Builder
	b.WriteString(`<div id="listing_results">`)
	for _, id := range ids {
		fmt.Fprintf(&b, `<div id="item%[1]d"><a href="/scenes/%[1]d" class="gen12 bold">Scene %[1]d</a></div>`, id)
	}
	b.WriteString(`</div>`)
	return b.String()
}

type walkResult struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

func runWalk(t *testing.T, handler http.HandlerFunc, studioPath string, opts scraper.ListOpts) walkResult {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sys/captcha" {
			return
		}
		handler(w, r)
	}))
	defer ts.Close()

	s := New()
	s.client = ts.Client()
	s.base = ts.URL
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, ts.URL+studioPath, opts)
	if err != nil {
		t.Fatal(err)
	}
	var res walkResult
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			res.scenes = append(res.scenes, r)
		case scraper.KindError:
			res.errs = append(res.errs, r.Err)
		case scraper.KindStoppedEarly:
			res.stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return res
}

func TestKnownSceneFinishesPage(t *testing.T) {
	var detailHits atomic.Int32
	res := runWalk(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/studios/x":
			_, _ = fmt.Fprint(w, cardsHTML(3, 2, 1))
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			detailHits.Add(1)
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}, "/studios/x", scraper.ListOpts{KnownIDs: map[string]bool{"2": true}})

	ids := map[string]bool{}
	for _, r := range res.scenes {
		ids[r.Scene.ID] = true
	}
	if len(ids) != 2 || !ids["3"] || !ids["1"] || !res.stopped || detailHits.Load() != 2 {
		t.Errorf("ids = %v, stopped = %v, detail fetches = %d; want 3 and 1, stopped, 2", ids, res.stopped, detailHits.Load())
	}
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	res := runWalk(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/studios/x":
			_, _ = fmt.Fprint(w, cardsHTML(5))
		case "/sys/page.php":
			_, _ = fmt.Fprint(w, cardsHTML())
		default:
			http.NotFound(w, r)
		}
	}, "/studios/x", scraper.ListOpts{})
	if len(res.errs) != 0 || len(res.scenes) != 1 {
		t.Fatalf("scenes = %d, errors = %v; want one marked scene and no bare error", len(res.scenes), res.errs)
	}
	r := res.scenes[0]
	if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title != "Scene 5" {
		t.Errorf("scene = %+v, err = %v; want listing fields, detail-missing and the error", r.Scene, r.Err)
	}
}

func TestClampedListingEnds(t *testing.T) {
	ids := make([]int, perPage)
	for i := range ids {
		ids[i] = i + 1
	}
	page := "<b>9999 Scenes</b>" + cardsHTML(ids...)
	res := runWalk(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/studios/x", r.URL.Path == "/sys/page.php":
			_, _ = fmt.Fprint(w, page)
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}, "/studios/x", scraper.ListOpts{})
	if len(res.scenes) != perPage {
		t.Errorf("got %d scenes, want %d (each once)", len(res.scenes), perPage)
	}
}

func TestEmptyFirstPageIsAnError(t *testing.T) {
	res := runWalk(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<div id="listing_results"></div>`)
	}, "/studios/x", scraper.ListOpts{})
	if len(res.errs) != 1 {
		t.Errorf("errors = %v, want one parse error", res.errs)
	}
}

func TestUnreadableDateIsReportedOnce(t *testing.T) {
	res := runWalk(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/studios/x":
			_, _ = fmt.Fprint(w, `<div id="listing_results">
<div id="item1"><a href="/scenes/1" class="gen12 bold">Good</a> May 25, 2026</div>
<div id="item2"><a href="/scenes/2" class="gen12 bold">Bad</a> Feb 30, 2026</div></div>`)
		case strings.HasPrefix(r.URL.Path, "/scenes/"):
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}, "/studios/x", scraper.ListOpts{})

	if len(res.scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(res.scenes))
	}
	for _, r := range res.scenes {
		if r.Scene.DetailMissing {
			t.Errorf("scene %s marked DetailMissing", r.Scene.ID)
		}
		if r.Scene.ID == "1" && r.Scene.Date.IsZero() {
			t.Error("good date was lost")
		}
	}
	if len(res.errs) != 1 || scraper.Classify(res.errs[0]) != scraper.FailureParse {
		t.Errorf("errors = %v, want one parse failure", res.errs)
	}
}
