package itspov

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// knownServer serves a two-card listing (page 2 renumbers the ids) and counts
// detail requests; ids in missing answer 404.
func knownServer(t *testing.T, total int, missing ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	listing := string(readFixture(t, "listing.html"))
	listing = strings.Replace(listing, ">326 videos<", ">"+itoa(total)+" videos<", 1)
	detail := readFixture(t, "detail.html")
	var details atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/videos/") {
			details.Add(1)
			for _, id := range missing {
				if strings.HasPrefix(r.URL.Path, "/videos/"+id+"/") {
					w.WriteHeader(http.StatusNotFound)
					return
				}
			}
			_, _ = w.Write(detail)
			return
		}
		page := listing
		if r.URL.Query().Get("page") == "2" {
			for _, id := range []string{"881934", "881966"} {
				page = strings.ReplaceAll(page, id, id+"2")
			}
		}
		_, _ = w.Write([]byte(page))
	}))
	t.Cleanup(srv.Close)
	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })
	return srv, &details
}

func TestKnownScenesAreNotFetched(t *testing.T) {
	srv, details := knownServer(t, 2)
	s := New()
	s.Client = srv.Client()
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		details.Store(0)
		return s.ListScenes(context.Background(), srv.URL, o)
	}, scraper.ListOpts{})
	// Last run knew one of two cards.
	if n := details.Load(); n != 1 {
		t.Errorf("detail requests with one stored scene = %d, want 1", n)
	}
}

func TestKnownSceneWhoseDetailIsGoneIsNotAnError(t *testing.T) {
	srv, details := knownServer(t, 2, "881934")
	s := New()
	s.Client = srv.Client()
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "881934"}: true}}
	ch, err := s.ListScenes(context.Background(), srv.URL, opts)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	stopped := false
	for r := range ch {
		switch {
		case r.Err != nil:
			t.Errorf("unexpected error: %v", r.Err)
		case r.Kind == scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case r.Kind == scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || ids[0] != "881966" || !stopped {
		t.Errorf("scenes = %v stopped = %v, want [881966] true", ids, stopped)
	}
	if n := details.Load(); n != 1 {
		t.Errorf("detail requests = %d, want 1", n)
	}
}

func TestPageWhereEveryDetailFailsDoesNotEndWalk(t *testing.T) {
	srv, _ := knownServer(t, perPage*2, "881934", "881966")
	s := New()
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	errs := 0
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
		}
	}
	if errs != 2 || len(ids) != 2 {
		t.Errorf("errors = %d scenes = %v, want 2 errors and the 2 scenes of page 2", errs, ids)
	}
}
