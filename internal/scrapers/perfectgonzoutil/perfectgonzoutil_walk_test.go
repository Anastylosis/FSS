package perfectgonzoutil

import (
	"context"
	"fmt"
	"hash/crc32"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func cardHTML(slug string) string {
	return fmt.Sprintf(`<div class="itemm" data-id="%d">
  <a class="bloc-link x" href="/movies/%s/" title='T %s'><img alt="0%%" src="https://m/%s.jpg"></a>
  <span class="nm-date">06/19/2026</span><p>Length: 10:00</p>
</div>`, crc32.ChecksumIEEE([]byte(slug)), slug, slug, slug)
}

// brokenCard matches the card wrapper but has no id or slug.
const brokenCard = `<div class="itemm"><span class="nm-name">x</span></div>`

func page(cards ...string) string {
	return `<html><body><div id="content-main">` + strings.Join(cards, "\n") + `</div></body></html>`
}

// walkServer serves /movies and /movies/page-N/ from pages; detail pages for
// slugs in fail answer 404, and every detail slug requested is recorded.
func walkServer(t *testing.T, pages map[string]string, fail string, hits *[]string) *Scraper {
	t.Helper()
	var mu sync.Mutex
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if body, ok := pages[path]; ok {
			_, _ = fmt.Fprint(w, body)
			return
		}
		if strings.HasPrefix(path, "/movies/") && !strings.HasPrefix(path, "/movies/page-") {
			slug := strings.Trim(strings.TrimPrefix(path, "/movies/"), "/")
			mu.Lock()
			*hits = append(*hits, slug)
			mu.Unlock()
			if slug == fail {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, `<p class="mg-md">Desc.</p>`)
			return
		}
		_, _ = fmt.Fprint(w, emptyHTML)
	}))
	t.Cleanup(ts.Close)
	return New(testConfig(ts.URL))
}

func run(t *testing.T, s *Scraper, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), s.cfg.SiteBase, opts)
	if err != nil {
		t.Fatal(err)
	}
	var res []scraper.SceneResult
	for r := range ch {
		res = append(res, r)
	}
	return res
}

func TestFailedDetailKeepsMarkedScene(t *testing.T) {
	var hits []string
	s := walkServer(t, map[string]string{"/movies": page(cardHTML("a"))}, "a", &hits)

	var scenes, errs int
	for _, r := range run(t, s, scraper.ListOpts{}) {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Err == nil || !r.Scene.DetailMissing || r.Scene.Title != "T a" {
				t.Errorf("scene %+v err %v, want a marked listing scene carrying the error", r.Scene, r.Err)
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 0 {
		t.Errorf("scenes = %d, errors = %d", scenes, errs)
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits []string
	s := walkServer(t, map[string]string{"/movies": page(cardHTML("a"), cardHTML("b"), cardHTML("c"))}, "", &hits)

	var ids []string
	var stopped bool
	for _, r := range run(t, s, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "allinternal", ID: "b"}: true},
	}) {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 2 || !stopped {
		t.Errorf("ids = %v stopped = %v, want the two unknown scenes and StoppedEarly", ids, stopped)
	}
	for _, h := range hits {
		if h == "b" {
			t.Errorf("detail requested for a known scene: %v", hits)
		}
	}
}

func TestEmptyFirstPageIsAnError(t *testing.T) {
	var hits []string
	s := walkServer(t, map[string]string{"/movies": emptyHTML}, "", &hits)

	var errs int
	for _, r := range run(t, s, scraper.ListOpts{}) {
		if r.Kind == scraper.KindError {
			errs++
		}
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}

func TestFilteredCardsDoNotEndWalk(t *testing.T) {
	// A full page of 24 wrappers, two unparseable: 22 usable cards must not
	// read as the last page.
	var first []string
	for i := range cardsPerPage - 2 {
		first = append(first, cardHTML(fmt.Sprintf("p1-%d", i)))
	}
	first = append(first, brokenCard, brokenCard)

	var hits []string
	s := walkServer(t, map[string]string{
		"/movies":         page(first...),
		"/movies/page-2/": page(cardHTML("p2-0")),
	}, "", &hits)

	n := 0
	for _, r := range run(t, s, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			n++
		}
	}
	if n != cardsPerPage-2+1 {
		t.Errorf("scenes = %d, want %d", n, cardsPerPage-1)
	}
}
