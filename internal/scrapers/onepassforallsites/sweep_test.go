package onepassforallsites

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func sweepServer(ids []int, failDetail bool, details *atomic.Int32) *httptest.Server {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/episode/") {
			details.Add(1)
			if failDetail {
				http.NotFound(w, r)
				return
			}
			var id int
			_, _ = fmt.Sscanf(r.URL.Path, "/episode/%d/", &id)
			_, _ = fmt.Fprintf(w, detailTpl, id, id, id, id)
			return
		}
		if r.URL.Query().Get("page") > "1" {
			return
		}
		_, _ = fmt.Fprint(w, buildListingPage(ts.URL, ids))
	}))
	return ts
}

func TestBadDateKeepsSceneComplete(t *testing.T) {
	var d atomic.Int32
	ts := sweepServer([]int{1}, false, &d)
	defer ts.Close()
	s := New()
	s.base = ts.URL
	body := strings.ReplaceAll(buildListingPage(ts.URL, []int{1}), "15 Jan 2026", "45 Jan 2026")
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/episode/") {
			_, _ = fmt.Fprintf(w, detailTpl, 1, 1, 1, 1)
			return
		}
		if r.URL.Query().Get("page") > "1" {
			return
		}
		_, _ = fmt.Fprint(w, body)
	})
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(scenes) != 1 || len(errs) != 1 || scenes[0].Scene.DetailMissing {
		t.Errorf("scenes=%d errs=%v missing=%v, want one complete scene and one error", len(scenes), errs, len(scenes) > 0 && scenes[0].Scene.DetailMissing)
	}
}

func TestFailedDetailWithoutTitleSendsOnlyError(t *testing.T) {
	var d atomic.Int32
	ts := sweepServer([]int{1}, true, &d)
	defer ts.Close()
	body := buildListingPage(ts.URL, []int{1})
	body = strings.ReplaceAll(body, ` title="Scene 1"`, ``)
	body = strings.ReplaceAll(body, `Performer 1 </a>`, ` </a>`)
	ts.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/episode/") {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("page") > "1" {
			return
		}
		_, _ = fmt.Fprint(w, body)
	})
	s := New()
	s.base = ts.URL
	if items := parseListingCards([]byte(body), ts.URL); len(items) != 1 || items[0].title != "" {
		t.Fatalf("fixture still has a title: %+v", items)
	}
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want 0 and 1", len(scenes), errs)
	}
}

func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	var d atomic.Int32
	ts := sweepServer([]int{3, 2, 1}, false, &d)
	defer ts.Close()
	s := New()
	s.base = ts.URL
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{})
	first, errs, _ := drain(ch)
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	if len(known) != 3 || len(errs) != 0 {
		t.Fatalf("first run: %d scenes, errs %v", len(known), errs)
	}
	d.Store(0)
	ch, _ = s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{KnownScenes: known})
	again, errs, stopped := drain(ch)
	if len(again) != 0 || !stopped || d.Load() != 0 || len(errs) != 0 {
		t.Errorf("scenes=%d stopped=%v details=%d errs=%v", len(again), stopped, d.Load(), errs)
	}
}
