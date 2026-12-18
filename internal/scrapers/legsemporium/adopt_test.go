package legsemporium

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func card(id, title, base string) string {
	return fmt.Sprintf(`<div class="o-cat-item e--video"><button class="a-btn-buy" data-id="%s" data-title="%s" data-price="5.00"></button><a href="%s/legsemporium.com/product/p%s"><img class="a-img" src="/t.jpg"></a></div>`, id, title, base, id)
}

type ajaxFn func(r *http.Request, page string) (html string, isLast bool, next int, status int)

// legsServer serves the homepage token, an empty leaf page, the ajax listing
// built by fn and a detail page (status detail).
func legsServer(fn ajaxFn, detail int, detailHits *sync.Map) *httptest.Server {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/":
			_, _ = fmt.Fprint(w, `<script>this.csrf = "tok"</script>`)
		case r.URL.Path == "/product-category" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			html, last, next, status := fn(r, r.Form.Get("page"))
			if status != 0 {
				http.Error(w, "boom", status)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"htmlMod":  []map[string]string{{"el": ".products-block", "value": strings.ReplaceAll(html, "BASE", ts.URL)}},
				"isLast":   last,
				"nextPage": next,
			})
		case strings.HasPrefix(r.URL.Path, "/product-category/"):
			_, _ = fmt.Fprint(w, `<html>leaf</html>`)
		case strings.HasPrefix(r.URL.Path, "/legsemporium.com/product/"):
			if detailHits != nil {
				detailHits.Store(r.URL.Path, true)
			}
			if detail != 0 {
				http.Error(w, "boom", detail)
				return
			}
			_, _ = fmt.Fprint(w, `<html>Duration 1:00</html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	return ts
}

func runAll(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ch, err := newWithBase(ts.URL).ListScenes(context.Background(), ts.URL+"/product-category/leaf", opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

// A known card ahead of an unknown one on the same page must not hide the
// unknown one, and the known card's product page is never fetched.
func TestKnownFirstCardFinishesPage(t *testing.T) {
	var hits sync.Map
	ts := legsServer(func(*http.Request, string) (string, bool, int, int) {
		return card("1", "Known", "BASE") + card("2", "New", "BASE"), true, 0, 0
	}, 0, &hits)
	defer ts.Close()

	known := map[scraper.SceneKey]bool{{SiteID: "legsemporium", ID: "1"}: true}
	ids := map[string]bool{}
	stopped := false
	for _, r := range runAll(t, ts, scraper.ListOpts{KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			ids[r.Scene.ID] = true
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || !ids["2"] || !stopped {
		t.Errorf("ids = %v stopped = %v, want only 2 and StoppedEarly", ids, stopped)
	}
	if _, ok := hits.Load("/legsemporium.com/product/p1"); ok {
		t.Error("product page of a known scene was fetched")
	}
}

// A failed detail page is one marked scene carrying the error, not an error
// plus an unmarked scene.
func TestFailedDetailIsOneMarkedScene(t *testing.T) {
	ts := legsServer(func(*http.Request, string) (string, bool, int, int) {
		return card("1", "One", "BASE"), true, 0, 0
	}, http.StatusNotFound, nil)
	defer ts.Close()

	var scenes, errs int
	for _, r := range runAll(t, ts, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if !r.Scene.DetailMissing || r.Err == nil {
				t.Errorf("scene %+v err %v, want marked with error", r.Scene, r.Err)
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 0 {
		t.Errorf("scenes = %d, standalone errors = %d, want 1 and 0", scenes, errs)
	}
}

// A listing page that fails late must not discard the pages before it.
func TestLateListingFailureKeepsEarlierPages(t *testing.T) {
	ts := legsServer(func(_ *http.Request, page string) (string, bool, int, int) {
		if page == "2" {
			return "", false, 0, http.StatusInternalServerError
		}
		return card("1", "One", "BASE"), false, 2, 0
	}, 0, nil)
	defer ts.Close()

	var scenes, errs int
	for _, r := range runAll(t, ts, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			t.Error("StoppedEarly after a failed listing")
		}
	}
	if scenes != 1 || errs == 0 {
		t.Errorf("scenes = %d errors = %d, want 1 scene and the error", scenes, errs)
	}
}

// A listing that keeps serving the same page with an advancing nextPage ends.
func TestRepeatedPageEndsTheWalk(t *testing.T) {
	var mu sync.Mutex
	posts := 0
	ts := legsServer(func(_ *http.Request, page string) (string, bool, int, int) {
		mu.Lock()
		posts++
		n := posts
		mu.Unlock()
		if n > 20 {
			return "", true, 0, 0
		}
		return card("1", "One", "BASE"), false, n + 1, 0
	}, 0, nil)
	defer ts.Close()

	runAll(t, ts, scraper.ListOpts{})
	mu.Lock()
	defer mu.Unlock()
	if posts > 4 {
		t.Errorf("made %d listing requests, want the walk to stop on the repeat", posts)
	}
}
