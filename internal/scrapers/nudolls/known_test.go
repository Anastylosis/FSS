package nudolls

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// knownServer serves page 1 with cards 1265 and 1135, page 2 with 1277 and
// 1278, and counts detail requests; ids in missing answer 404.
func knownServer(t *testing.T, missing ...string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var details atomic.Int32
	card := func(id string) string {
		return fmt.Sprintf(`<div class="item"><a href="/x-video-%s.html" class="cover"><img src="/pub/content/%s/m.jpg"></a></div>`, id, id)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/videos.html"):
			switch r.URL.Query().Get("page") {
			case "1":
				_, _ = fmt.Fprint(w, "<html>"+card("1265")+card("1135")+"</html>")
			case "2":
				_, _ = fmt.Fprint(w, "<html>"+card("1277")+card("1278")+"</html>")
			default:
				_, _ = fmt.Fprint(w, "<html>none</html>")
			}
		case strings.Contains(r.URL.Path, "-video-"):
			details.Add(1)
			for _, id := range missing {
				if strings.Contains(r.URL.Path, "video-"+id+".html") {
					w.WriteHeader(http.StatusNotFound)
					return
				}
			}
			_, _ = fmt.Fprint(w, detailHTML("Title", "kira", "104", "Kira", "/pub/c.jpg"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })
	return srv, &details
}

func TestKnownScenesAreNotFetched(t *testing.T) {
	srv, details := knownServer(t)
	s := &Scraper{Client: srv.Client()}
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		details.Store(0)
		return s.ListScenes(context.Background(), "studioURL", o)
	}, scraper.ListOpts{})
	// Last run knew one card of page 1, then stopped after that page.
	if n := details.Load(); n != 1 {
		t.Errorf("detail requests with one stored scene = %d, want 1", n)
	}
}

func TestKnownSceneWhoseDetailIsGoneIsNotAnError(t *testing.T) {
	srv, details := knownServer(t, "1265")
	s := &Scraper{Client: srv.Client()}
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "1265"}: true}}
	ch, err := s.ListScenes(context.Background(), "studioURL", opts)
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
	if len(ids) != 1 || ids[0] != "1135" || !stopped {
		t.Errorf("scenes = %v stopped = %v, want [1135] true", ids, stopped)
	}
	if n := details.Load(); n != 1 {
		t.Errorf("detail requests = %d, want 1", n)
	}
}

func TestPageWhereEveryDetailFailsDoesNotEndWalk(t *testing.T) {
	srv, _ := knownServer(t, "1265", "1135")
	s := &Scraper{Client: srv.Client()}
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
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
