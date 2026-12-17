package elxupdateutil

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

type walkResult struct {
	scenes  []models.Scene
	errs    []error
	stopped bool
}

func drain(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) walkResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, url, opts)
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}
	var r walkResult
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			r.scenes = append(r.scenes, res.Scene)
		case scraper.KindError:
			r.errs = append(r.errs, res.Err)
		case scraper.KindStoppedEarly:
			r.stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return r
}

// pageServer serves listing fixtures by page number (the last one repeats
// forever, like the tour) and records which detail pages were asked for.
func pageServer(t *testing.T, pages ...string) (*Scraper, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var details []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/tour/updates/") {
			mu.Lock()
			details = append(details, r.URL.Path)
			mu.Unlock()
			_, _ = w.Write(serveFixture(t, "detail.html", srv.URL))
			return
		}
		n := 0
		for i := 1; i <= 9; i++ {
			if strings.Contains(r.URL.Path, "movies_"+string(rune('0'+i))+"_d.html") {
				n = i
			}
		}
		idx := min(max(n, 1), len(pages)) - 1
		if n > len(pages) && len(pages) == 2 && n%2 == 1 {
			idx = 0 // cycle A,B,A,B
		}
		_, _ = w.Write(serveFixture(t, pages[idx], srv.URL))
	}))
	t.Cleanup(srv.Close)
	s := newFor("pawged")
	s.base = srv.URL
	return s, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), details...)
	}
}

func TestKnownSceneFinishesThePageAndSkipsItsDetail(t *testing.T) {
	s, details := pageServer(t, "listing_page1.html")
	cards := parseListing(readFixture(t, "listing_page1.html"), false)
	known := cards[0].id

	r := drain(t, s, "https://pawged.com/", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "pawged", ID: known}: true},
	})
	if len(r.scenes) != 1 || r.scenes[0].ID != cards[1].id {
		t.Fatalf("scenes = %v, want the unknown card after the known one", r.scenes)
	}
	if !r.stopped {
		t.Error("want StoppedEarly")
	}
	if len(details()) != 1 {
		t.Errorf("detail requests = %v, want one (none for the known scene)", details())
	}
}

func TestFailedListingPageKeepsEarlierPages(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d.html"):
			_, _ = w.Write(serveFixture(t, "listing_page1.html", srv.URL))
		case strings.Contains(r.URL.Path, "movies_2_d.html"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = w.Write(serveFixture(t, "detail.html", srv.URL))
		}
	}))
	defer srv.Close()
	s := newFor("pawged")
	s.base = srv.URL

	r := drain(t, s, "https://pawged.com/", scraper.ListOpts{})
	if len(r.errs) != 1 || !strings.Contains(r.errs[0].Error(), "page 2") {
		t.Errorf("errs = %v, want the page 2 failure", r.errs)
	}
	if len(r.scenes) != 2 {
		t.Errorf("scenes = %d, want the 2 from page 1", len(r.scenes))
	}
}

func TestEmptyFirstPageIsAParseErrorOnlyForTheWholeCatalogue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html><body>nothing</body></html>"))
	}))
	defer srv.Close()
	s := newFor("pawged")
	s.base = srv.URL

	r := drain(t, s, "https://pawged.com/", scraper.ListOpts{})
	if len(r.errs) != 1 || scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", r.errs)
	}
	r = drain(t, s, "https://pawged.com/tour/categories/PAWG.html", scraper.ListOpts{})
	if len(r.errs) != 0 {
		t.Errorf("category listing errs = %v, want none", r.errs)
	}
}

func TestPageOfUnusableCardsDoesNotEndTheWalk(t *testing.T) {
	s, _ := pageServer(t, "listing_linkless.html", "listing_page2.html")
	r := drain(t, s, "https://pawged.com/", scraper.ListOpts{})
	if len(r.scenes) != 1 {
		t.Errorf("scenes = %d, want the one from page 2", len(r.scenes))
	}
}

func TestCyclingPagesEndTheWalk(t *testing.T) {
	s, _ := pageServer(t, "listing_page1.html", "listing_page2.html")
	r := drain(t, s, "https://pawged.com/", scraper.ListOpts{})
	if len(r.scenes) != 3 {
		t.Errorf("scenes = %d, want 3", len(r.scenes))
	}
}
