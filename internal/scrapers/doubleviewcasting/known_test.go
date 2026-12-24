package doubleviewcasting

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func card(id, title string) string {
	return fmt.Sprintf(`<li><a class="thumb" href="/scene/id/%s" title="%s"><span class="title">%s <span class="date">Added: January 15, 2014</span></span><img src="/t/%s.jpg" /></a></li>`, id, title, title, id)
}

func page(cards ...string) string {
	return "<html><body><ul>" + strings.Join(cards, "") + "</ul></body></html>"
}

type fakeSite struct {
	mu       sync.Mutex
	details  map[string]int
	pages    map[string]string
	notFound map[string]bool
}

func (f *fakeSite) serve(t *testing.T) *Scraper {
	t.Helper()
	f.details = map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/scene/id/") {
			f.mu.Lock()
			f.details[r.URL.Path]++
			f.mu.Unlock()
			if f.notFound[r.URL.Path] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprint(w, detailHTML())
			return
		}
		if p, ok := f.pages[r.URL.Path]; ok {
			_, _ = fmt.Fprint(w, p)
			return
		}
		_, _ = fmt.Fprint(w, "<html><body></body></html>")
	}))
	t.Cleanup(ts.Close)
	orig := siteBase
	siteBase = ts.URL
	t.Cleanup(func() { siteBase = orig })
	return &Scraper{Client: ts.Client()}
}

func (f *fakeSite) reset() {
	f.mu.Lock()
	clear(f.details)
	f.mu.Unlock()
}

func drainAll(t *testing.T, s *Scraper, opts scraper.ListOpts) ([]models.Scene, []error) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), "studioURL", opts)
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	var errs []error
	for r := range ch {
		if r.Err != nil {
			errs = append(errs, r.Err)
		}
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r.Scene)
		}
	}
	return scenes, errs
}

func twoPages() map[string]string {
	return map[string]string{
		"/scenes/page/1": page(card("353", "A one"), card("325", "A two")),
		"/scenes/page/2": page(card("253", "B one"), card("225", "B two")),
	}
}

func TestKnownScenesRoundTripSkipsDetail(t *testing.T) {
	f := &fakeSite{pages: twoPages()}
	s := f.serve(t)
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		f.reset()
		return s.ListScenes(context.Background(), "studioURL", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 4 {
		t.Fatalf("first run emitted %d scenes, want 4", len(first))
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := f.details["/scene/id/"+first[0].ID]; n != 0 {
		t.Errorf("detail requested for stored scene %s: %v", first[0].ID, f.details)
	}
	if len(f.details) != 1 {
		t.Errorf("one known: %d detail requests, want the one other card on its page: %v", len(f.details), f.details)
	}
}

func TestStoredSceneWithBrokenDetailIsNeitherReportedNorMarked(t *testing.T) {
	f := &fakeSite{pages: twoPages(), notFound: map[string]bool{"/scene/id/353": true}}
	s := f.serve(t)
	scenes, errs := drainAll(t, s, scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "353"}: true},
	})
	if len(errs) != 0 {
		t.Errorf("errors = %v, want none", errs)
	}
	if len(scenes) != 1 || scenes[0].ID != "325" || scenes[0].DetailMissing {
		t.Errorf("scenes = %+v, want only the healthy card of the stored scene's page", scenes)
	}
}

func TestEmptyTitleWithFailedDetailIsOnlyAnError(t *testing.T) {
	f := &fakeSite{
		pages:    map[string]string{"/scenes/page/1": page(card("353", ""), card("325", "Kept"))},
		notFound: map[string]bool{"/scene/id/353": true},
	}
	s := f.serve(t)
	scenes, errs := drainAll(t, s, scraper.ListOpts{})
	if len(errs) != 1 {
		t.Fatalf("errors = %v, want exactly one", errs)
	}
	if len(scenes) != 1 || scenes[0].ID != "325" {
		t.Errorf("scenes = %+v, want only 325", scenes)
	}
}

func TestPageOfDroppedScenesDoesNotEndTheWalk(t *testing.T) {
	f := &fakeSite{
		pages: map[string]string{
			"/scenes/page/1": page(card("353", ""), card("325", "")),
			"/scenes/page/2": page(card("253", "B one"), card("225", "B two")),
		},
		notFound: map[string]bool{"/scene/id/353": true, "/scene/id/325": true},
	}
	s := f.serve(t)
	scenes, errs := drainAll(t, s, scraper.ListOpts{})
	if len(errs) != 2 {
		t.Errorf("errors = %v, want one per dropped scene", errs)
	}
	if len(scenes) != 2 || scenes[0].DetailMissing || scenes[1].DetailMissing {
		t.Errorf("scenes = %+v, want page 2's two scenes", scenes)
	}
}
