package adultdoorwayutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

var listingPathRe = regexp.MustCompile(`^/tour/categories/[^/]*?_(\d+)_d\.html$`)

type fakeTour struct {
	mu        sync.Mutex
	hits      map[string]int
	detail404 map[string]bool
}

// newFakeTour serves pages by listing page number; a page not in the map is a 404.
func newFakeTour(t *testing.T, pages map[int]string) (*fakeTour, *httptest.Server) {
	t.Helper()
	ft := &fakeTour{hits: map[string]int{}, detail404: map[string]bool{}}
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ft.mu.Lock()
		ft.hits[r.URL.Path]++
		miss := ft.detail404[strings.TrimPrefix(r.URL.Path, "/tour/trailers/")]
		ft.mu.Unlock()
		if m := listingPathRe.FindStringSubmatch(r.URL.Path); m != nil {
			n, _ := strconv.Atoi(m[1])
			body, ok := pages[n]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, strings.ReplaceAll(body, "https://tour5m.facialabuse.com", ts.URL))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/tour/trailers/") && !miss {
			_, _ = fmt.Fprint(w, detailHTML)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(ts.Close)
	return ft, ts
}

func (ft *fakeTour) hit(path string) int {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	return ft.hits[path]
}

type collected struct {
	scenes       []scraper.SceneResult
	errs         []error
	stoppedEarly bool
}

func runScrape(t *testing.T, ts *httptest.Server, studioURL string, opts scraper.ListOpts) collected {
	t.Helper()
	ch, err := New(testConfig(ts.URL)).ListScenes(context.Background(), studioURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	var c collected
	timeout := time.After(20 * time.Second)
	for {
		select {
		case r, ok := <-ch:
			if !ok {
				return c
			}
			switch r.Kind {
			case scraper.KindScene:
				c.scenes = append(c.scenes, r)
			case scraper.KindError:
				c.errs = append(c.errs, r.Err)
			case scraper.KindStoppedEarly:
				c.stoppedEarly = true
			}
		case <-timeout:
			t.Fatal("scrape did not finish")
		}
	}
}

// A known card that is not the last on its page must not cut the page short:
// the cards after it are new.
func TestKnownCardFinishesItsPage(t *testing.T) {
	ft, ts := newFakeTour(t, map[int]string{1: listingHTMLVideothumb, 2: listingHTMLVideothumb})
	got := runScrape(t, ts, ts.URL, scraper.ListOpts{
		Workers: 1,
		KnownScenes: map[scraper.SceneKey]bool{
			{SiteID: "facialabuse", ID: "pale-in-the-tail"}: true,
		},
	})
	if len(got.scenes) != 1 || got.scenes[0].Scene.ID != "filthiest-depths-of-depravity" {
		t.Fatalf("scenes = %d, want only the card after the known one", len(got.scenes))
	}
	if !got.stoppedEarly {
		t.Error("want StoppedEarly")
	}
	if n := ft.hit("/tour/trailers/pale-in-the-tail.html"); n != 0 {
		t.Errorf("known scene's detail fetched %d times", n)
	}
	if n := ft.hit("/tour/categories/movies_2_d.html"); n != 0 {
		t.Errorf("page 2 fetched %d times after the known page", n)
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	ft, ts := newFakeTour(t, map[int]string{1: listingHTMLVideothumb, 2: emptyListingHTML})
	ft.detail404["pale-in-the-tail.html"] = true
	got := runScrape(t, ts, ts.URL, scraper.ListOpts{Workers: 1})
	if len(got.scenes) != 2 || len(got.errs) != 0 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no stray error", len(got.scenes), got.errs)
	}
	for _, r := range got.scenes {
		if r.Scene.ID != "pale-in-the-tail" {
			continue
		}
		if !r.Scene.DetailMissing || r.Err == nil {
			t.Errorf("DetailMissing=%v Err=%v, want both set", r.Scene.DetailMissing, r.Err)
		}
		if r.Scene.Title != "Pale in the Tail" || r.Scene.Thumbnail == "" {
			t.Errorf("listing fields lost: %+v", r.Scene)
		}
		return
	}
	t.Fatal("scene with the failed detail was dropped")
}

func TestEmptyFirstPageOfCatalogueIsAnError(t *testing.T) {
	_, ts := newFakeTour(t, map[int]string{1: emptyListingHTML})
	got := runScrape(t, ts, ts.URL, scraper.ListOpts{})
	if len(got.errs) != 1 || len(got.scenes) != 0 {
		t.Fatalf("errs=%v scenes=%d, want one error", got.errs, len(got.scenes))
	}
	got = runScrape(t, ts, ts.URL+"/tour/categories/Anal_1_d.html", scraper.ListOpts{})
	if len(got.errs) != 0 {
		t.Errorf("an empty category reported %v", got.errs)
	}
}

func TestFailedListingPageIsAnError(t *testing.T) {
	_, ts := newFakeTour(t, map[int]string{1: listingHTMLVideothumb})
	got := runScrape(t, ts, ts.URL, scraper.ListOpts{Workers: 1})
	if len(got.scenes) != 2 || len(got.errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and the page 2 error", len(got.scenes), got.errs)
	}
}

// Cards that fail to parse are not the end of the catalogue.
func TestUnparsedCardsDoNotEndTheWalk(t *testing.T) {
	junk := `<div class="item-update x"><div class="item-title"><a href="/nothing">x</a></div></div><!--//item-update-->`
	_, ts := newFakeTour(t, map[int]string{1: junk, 2: listingHTMLVideothumb, 3: emptyListingHTML})
	got := runScrape(t, ts, ts.URL, scraper.ListOpts{Workers: 1})
	if len(got.scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v, want 2 from page 2", len(got.scenes), got.errs)
	}
}

// An origin that clamps ?page=N back to page 1 must end the walk, with each
// distinct card sent once.
func TestClampedPagingEndsTheWalk(t *testing.T) {
	var mu sync.Mutex
	var pages int
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/tour/categories/") {
			mu.Lock()
			pages++
			mu.Unlock()
			_, _ = fmt.Fprint(w, strings.ReplaceAll(listingHTMLVideothumb, "https://tour5m.facialabuse.com", "http://"+r.Host))
			return
		}
		_, _ = fmt.Fprint(w, detailHTML)
	}))
	defer ts.Close()

	got := runScrape(t, ts, ts.URL, scraper.ListOpts{})
	if len(got.scenes) != 2 {
		t.Errorf("scenes=%d, want the 2 distinct cards once each", len(got.scenes))
	}
	mu.Lock()
	defer mu.Unlock()
	if pages > 2 {
		t.Errorf("fetched %d listing pages, want the walk to stop on the first repeat", pages)
	}
}
