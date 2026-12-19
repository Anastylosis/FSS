package evolvedfights

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func card2(id, slug string) string {
	return fmt.Sprintf(`<div class="latestUpdateB" data-setid="%s"><h4 class="link_bright"><a href="https://evolvedfights.com/scenes/%s_vids.html">T%s</a></h4></div>`, id, slug, id)
}

func serve(detail http.HandlerFunc, hits *[]string) *httptest.Server {
	var mu sync.Mutex
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/categories/updates_1_"):
			_, _ = fmt.Fprint(w, "<html>"+card2("1", "one")+card2("2", "two")+"</html>")
		case strings.Contains(r.URL.Path, "/categories/updates_2_"):
			_, _ = fmt.Fprint(w, "<html>"+card2("3", "three")+"</html>")
		case strings.Contains(r.URL.Path, "_vids.html"):
			mu.Lock()
			*hits = append(*hits, r.URL.Path)
			mu.Unlock()
			detail(w, r)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
}

func run(t *testing.T, ts *httptest.Server, sort string, opts scraper.ListOpts) (got []scraper.SceneResult) {
	t.Helper()
	s := newScraper(siteConfig{SiteID: "evolvedfights", Studio: "EF", Base: ts.URL, Listing: "updates", Sort: sort})
	ch, err := s.ListScenes(context.Background(), ts.URL, opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		got = append(got, r)
	}
	return got
}

func count(got []scraper.SceneResult, k scraper.ResultKind) (n int) {
	for _, r := range got {
		if r.Kind == k {
			n++
		}
	}
	return n
}

func TestFailedDetailKeepsOneMarkedScene(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusNotFound) }, &hits)
	defer ts.Close()
	got := run(t, ts, "p", scraper.ListOpts{})
	if count(got, scraper.KindScene) != 3 || count(got, scraper.KindError) != 0 {
		t.Fatalf("results = %+v", got)
	}
	for _, r := range got {
		if r.Kind == scraper.KindScene && (!r.Scene.DetailMissing || r.Err == nil) {
			t.Errorf("scene %s not marked", r.Scene.ID)
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, detailFixture) }, &hits)
	defer ts.Close()
	// Date sort: a stored scene ends the walk after its page.
	got := run(t, ts, "d", scraper.ListOpts{KnownIDs: map[string]bool{"1": true}})
	if count(got, scraper.KindScene) != 1 || count(got, scraper.KindStoppedEarly) != 1 || strings.Contains(strings.Join(hits, ","), "three_vids") {
		t.Errorf("results = %+v", got)
	}
	if strings.Contains(strings.Join(hits, ","), "one_vids") {
		t.Errorf("detail fetched for known scene: %v", hits)
	}
}

func TestMissingDateIsNotAnError(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, "<html></html>") }, &hits)
	defer ts.Close()
	got := run(t, ts, "p", scraper.ListOpts{})
	if count(got, scraper.KindScene) != 3 || count(got, scraper.KindError) != 0 {
		t.Errorf("want 3 scenes and no error, got %+v", got)
	}
}

func TestUnparsableDateIsReportedBesideCompleteScene(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, `<ul class="videoInfo"><li>13/45/2019</li></ul>`)
	}, &hits)
	defer ts.Close()
	got := run(t, ts, "p", scraper.ListOpts{})
	if count(got, scraper.KindScene) != 3 || count(got, scraper.KindError) != 3 {
		t.Fatalf("want 3 scenes and one error each, got %+v", got)
	}
	for _, r := range got {
		if r.Kind == scraper.KindScene && r.Scene.DetailMissing {
			t.Errorf("scene %s marked detailMissing for a bad date", r.Scene.ID)
		}
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	for _, sort := range []string{"p", "d"} {
		var hits []string
		ts := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, detailFixture) }, &hits)
		first := run(t, ts, sort, scraper.ListOpts{})
		known := map[scraper.SceneKey]bool{}
		for _, r := range first {
			if r.Kind == scraper.KindScene {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
		}
		if len(known) != 3 {
			t.Fatalf("%s: first run emitted %d scenes", sort, len(known))
		}
		hits = nil
		got := run(t, ts, sort, scraper.ListOpts{KnownScenes: known})
		if count(got, scraper.KindScene) != 0 || count(got, scraper.KindStoppedEarly) != 1 || len(hits) != 0 {
			t.Errorf("%s: results = %+v, detail hits %v", sort, got, hits)
		}
		ts.Close()
	}
}

func TestPopularSortOnlyEndsOnAllKnownPage(t *testing.T) {
	var hits []string
	ts := serve(func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, detailFixture) }, &hits)
	defer ts.Close()
	got := run(t, ts, "p", scraper.ListOpts{KnownIDs: map[string]bool{"1": true}})
	if count(got, scraper.KindScene) != 2 {
		t.Errorf("a partly known popularity page must not stop the walk: %+v", got)
	}
}
