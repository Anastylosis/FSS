package missaxutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func card(base string, id int, linked bool) string {
	link := fmt.Sprintf(`<a href="%s/tour/trailers/Scene-%d.html" title="Scene %d">`, base, id, id)
	if !linked {
		link = `<a href="/tour/photos/x.html" title="photos">`
	}
	return fmt.Sprintf(`<div class="photo-thumb video-thumb">%s<img src0_1x="https://cdn.example.com/tour/content/contentthumbs/1/1/%d-1x.jpg" /></a>
<p class="model-name"><a href="/m">Actor</a></p></div><!-- end photo-thumb -->`, link, id)
}

type crawlSite struct {
	*httptest.Server
	mu       sync.Mutex
	detail   []string
	listings []string
}

func newCrawlSite(t *testing.T, pages map[string]func(base string) string, detailStatus func(path string) int) *crawlSite {
	cs := &crawlSite{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cs.mu.Lock()
		defer cs.mu.Unlock()
		if strings.Contains(r.URL.Path, "/trailers/") {
			cs.detail = append(cs.detail, r.URL.Path)
			if detailStatus != nil {
				if code := detailStatus(r.URL.Path); code != 0 {
					http.Error(w, "boom", code)
					return
				}
			}
			_, _ = w.Write([]byte(fixtureDetailPage))
			return
		}
		cs.listings = append(cs.listings, r.URL.Path)
		if f, ok := pages[r.URL.Path]; ok {
			_, _ = w.Write([]byte(f(cs.URL)))
			return
		}
		_, _ = w.Write([]byte(`<html></html>`))
	}))
	t.Cleanup(cs.Close)
	return cs
}

func (cs *crawlSite) scraper() *Scraper {
	return &Scraper{cfg: testCfg, client: cs.Client(), base: cs.URL}
}

type collected struct {
	ids          []string
	errs         []error
	missing      int
	stoppedEarly bool
}

func collect(ch <-chan scraper.SceneResult) collected {
	var c collected
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			c.ids = append(c.ids, r.Scene.ID)
			if r.Scene.DetailMissing {
				c.missing++
			}
			if r.Err != nil {
				c.errs = append(c.errs, r.Err)
			}
		case scraper.KindError:
			c.errs = append(c.errs, r.Err)
		case scraper.KindStoppedEarly:
			c.stoppedEarly = true
		}
	}
	return c
}

func page(ids ...int) func(string) string {
	return func(base string) string {
		var sb strings.Builder
		for _, id := range ids {
			sb.WriteString(card(base, id, true))
		}
		return sb.String()
	}
}

func TestKnownFirstCardFinishesPage(t *testing.T) {
	cs := newCrawlSite(t, map[string]func(string) string{
		"/tour/categories/movies_1_d.html": page(1001, 1002, 1003),
	}, nil)
	ch, _ := cs.scraper().ListScenes(context.Background(), cs.URL, scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "testsite", ID: "1001"}: true},
	})
	got := collect(ch)
	if len(got.ids) != 2 {
		t.Errorf("scenes = %v, want the two unknown cards of the page", got.ids)
	}
	if !got.stoppedEarly {
		t.Error("expected StoppedEarly")
	}
	for _, p := range cs.detail {
		if strings.Contains(p, "Scene-1001") {
			t.Errorf("detail requested for a known scene: %s", p)
		}
	}
	if len(cs.listings) != 1 {
		t.Errorf("listing pages fetched = %v, want only page 1", cs.listings)
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	cs := newCrawlSite(t, map[string]func(string) string{
		"/tour/categories/movies_1_d.html": page(1001, 1002),
	}, func(p string) int {
		if strings.Contains(p, "Scene-1002") {
			return http.StatusInternalServerError
		}
		return 0
	})
	ch, _ := cs.scraper().ListScenes(context.Background(), cs.URL, scraper.ListOpts{Workers: 1})
	got := collect(ch)
	if len(got.ids) != 2 || got.missing != 1 || len(got.errs) != 1 {
		t.Errorf("scenes=%v missing=%d errs=%v, want 2 scenes, 1 marked, 1 error", got.ids, got.missing, got.errs)
	}
}

func TestEndsOnRawCardCount(t *testing.T) {
	cs := newCrawlSite(t, map[string]func(string) string{
		"/tour/categories/movies_1_d.html": page(1001),
		"/tour/categories/movies_2_d.html": func(base string) string { return card(base, 1, false) },
		"/tour/categories/movies_3_d.html": page(1003),
	}, nil)
	ch, _ := cs.scraper().ListScenes(context.Background(), cs.URL, scraper.ListOpts{Workers: 1})
	got := collect(ch)
	if len(got.ids) != 2 {
		t.Errorf("scenes = %v, want 1001 and 1003 (a page of unlinked cards is not the end)", got.ids)
	}
}

func TestClampedPastTheEndPageDoesNotLoop(t *testing.T) {
	pages := map[string]func(string) string{"/tour/categories/movies_1_d.html": page(1001, 1002)}
	for p := 2; p < 40; p++ {
		pages[fmt.Sprintf("/tour/categories/movies_%d_d.html", p)] = page(1003)
	}
	cs := newCrawlSite(t, pages, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, _ := cs.scraper().ListScenes(ctx, cs.URL, scraper.ListOpts{Workers: 1})
	got := collect(ch)
	if len(got.ids) != 3 {
		t.Errorf("scenes = %v, want 3", got.ids)
	}
	if len(cs.listings) > 6 {
		t.Errorf("walk fetched %d listing pages, want it to stop on the repeat", len(cs.listings))
	}
}

func TestEmptyFirstPageIsAnError(t *testing.T) {
	cs := newCrawlSite(t, nil, nil)
	ch, _ := cs.scraper().ListScenes(context.Background(), cs.URL, scraper.ListOpts{Workers: 1})
	got := collect(ch)
	if len(got.errs) != 1 {
		t.Errorf("errs = %v, want one parse error for an empty catalogue", got.errs)
	}
}

func TestEmptyModelPageIsQuiet(t *testing.T) {
	cs := newCrawlSite(t, nil, nil)
	ch, _ := cs.scraper().ListScenes(context.Background(), cs.URL+"/tour/models/Nobody.html", scraper.ListOpts{Workers: 1})
	got := collect(ch)
	if len(got.errs) != 0 || len(got.ids) != 0 {
		t.Errorf("ids=%v errs=%v, want nothing", got.ids, got.errs)
	}
}

func TestListingPageFailureIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusForbidden)
	}))
	defer ts.Close()
	s := &Scraper{cfg: testCfg, client: ts.Client(), base: ts.URL}
	ch, _ := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 1})
	got := collect(ch)
	if len(got.errs) != 1 {
		t.Errorf("errs = %v, want one", got.errs)
	}
}

func TestModelPageSkipsKnownBeforeDetail(t *testing.T) {
	cs := newCrawlSite(t, map[string]func(string) string{
		"/tour/models/ActorA.html": page(1001, 1002),
	}, nil)
	ch, _ := cs.scraper().ListScenes(context.Background(), cs.URL+"/tour/models/ActorA.html", scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "testsite", ID: "1002"}: true},
	})
	got := collect(ch)
	if len(got.ids) != 1 || !got.stoppedEarly {
		t.Errorf("ids=%v stoppedEarly=%v", got.ids, got.stoppedEarly)
	}
	if len(cs.detail) != 1 {
		t.Errorf("detail requests = %v, want 1", cs.detail)
	}
}

func TestCancelClosesChannel(t *testing.T) {
	cs := newCrawlSite(t, map[string]func(string) string{
		"/tour/categories/movies_1_d.html": page(1001, 1002, 1003, 1004),
	}, nil)
	ctx, cancel := context.WithCancel(context.Background())
	ch, _ := cs.scraper().ListScenes(ctx, cs.URL, scraper.ListOpts{Workers: 1, Delay: 50 * time.Millisecond})
	<-ch
	cancel()
	done := make(chan struct{})
	go func() {
		for r := range ch {
			if r.Kind == scraper.KindScene && r.Scene.ID == "" {
				t.Error("blank scene after cancel")
			}
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("channel not closed after cancel")
	}
}
