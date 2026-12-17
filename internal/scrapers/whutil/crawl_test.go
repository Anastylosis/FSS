package whutil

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

func item(id string) string {
	return fmt.Sprintf(`{"id":1,"setid":%q,"title":"T%s","category":"","date":"01/01/2026","image":"/i.jpg","cs_ribbon":0}`, id, id)
}

type walkServer struct {
	*httptest.Server
	mu   sync.Mutex
	hits []string
}

func (w *walkServer) paths() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.hits...)
}

// newWalkServer serves list(page) for set/list and a detail body for set/data
// unless the set ID is in failing.
func newWalkServer(t *testing.T, list func(page string) string, failing map[string]bool) *walkServer {
	t.Helper()
	w := &walkServer{}
	w.Server = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		w.mu.Lock()
		w.hits = append(w.hits, r.URL.Path+"?"+r.URL.RawQuery)
		w.mu.Unlock()
		switch r.URL.Path {
		case "/api/v1/set/list":
			_, _ = fmt.Fprint(rw, list(r.URL.Query().Get("page")))
		case "/api/v1/set/data":
			if failing[r.URL.Query().Get("setid")] {
				http.Error(rw, "boom", http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprint(rw, detailJSON)
		default:
			http.NotFound(rw, r)
		}
	}))
	t.Cleanup(w.Close)
	return w
}

func walk(t *testing.T, ts *walkServer, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	s := New(SiteConfig{SiteID: "testsite", Domain: "example.com", StudioName: "Test", APIBase: ts.URL + "/api/v1/", DetailPath: "/set/detail/"})
	s.Client = ts.Client()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out := make(chan scraper.SceneResult)
	go s.Run(ctx, "https://www.example.com", opts, out)
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return scenes, errs, stopped
}

func TestKnownSceneFinishesPageAndSkipsDetail(t *testing.T) {
	page1 := `{"latest":[[` + item("1") + `,` + item("2") + `,` + item("3") + `]],"count":"4","pages":2}`
	ts := newWalkServer(t, func(string) string { return page1 }, nil)
	known := map[scraper.SceneKey]bool{{SiteID: "testsite", ID: "2"}: true}
	scenes, errs, stopped := walk(t, ts, scraper.ListOpts{Workers: 1, KnownScenes: known})
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	got := map[string]bool{}
	for _, r := range scenes {
		got[r.Scene.ID] = true
	}
	if len(got) != 2 || !got["1"] || !got["3"] {
		t.Errorf("scenes = %v, want 1 and 3", got)
	}
	if !stopped {
		t.Error("no StoppedEarly")
	}
	for _, p := range ts.paths() {
		if strings.Contains(p, "setid=2") || strings.Contains(p, "page=2") {
			t.Errorf("unexpected request %s", p)
		}
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	ts := newWalkServer(t, func(string) string { return `{"latest":[[` + item("1") + `,` + item("2") + `]],"count":"2","pages":1}` }, map[string]bool{"1": true})
	scenes, errs, _ := walk(t, ts, scraper.ListOpts{Workers: 1})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	for _, r := range scenes {
		if r.Scene.ID == "1" && (!r.Scene.DetailMissing || r.Err == nil || r.Scene.Title != "T1") {
			t.Errorf("scene 1 = %+v err=%v, want listing fields, DetailMissing and an error", r.Scene, r.Err)
		}
		if r.Scene.ID == "2" && (r.Err != nil || r.Scene.Duration == 0) {
			t.Errorf("scene 2 = %+v err=%v, want full detail", r.Scene, r.Err)
		}
	}
	if len(errs) != 0 {
		t.Errorf("plain errors = %v", errs)
	}
}

func TestClampedPastTheEndPagesDoNotLoop(t *testing.T) {
	// A backend that ignores the page number and states no page count.
	ts := newWalkServer(t, func(string) string { return `{"latest":[[` + item("1") + `,` + item("2") + `]],"count":"2"}` }, nil)
	scenes, _, _ := walk(t, ts, scraper.ListOpts{Workers: 1})
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if n := len(ts.paths()); n > 8 {
		t.Errorf("%d requests, want the repeat guard to end the walk early", n)
	}
}

func TestComingSoonPageDoesNotEndWalk(t *testing.T) {
	soon := `{"id":9,"setid":"9","title":"S","date":"01/01/2026","image":"/i.jpg","cs_ribbon":1}`
	ts := newWalkServer(t, func(p string) string {
		if p == "1" {
			return `{"latest":[[` + soon + `]],"count":"2","pages":2}`
		}
		return `{"latest":[[` + item("1") + `]],"count":"2","pages":2}`
	}, nil)
	scenes, errs, _ := walk(t, ts, scraper.ListOpts{Workers: 1})
	if len(scenes) != 1 || len(errs) != 0 {
		t.Errorf("scenes=%d errs=%v, want the page-2 scene and no error", len(scenes), errs)
	}
}

func TestEmptyFirstPageIsAParseError(t *testing.T) {
	ts := newWalkServer(t, func(string) string { return `{"latest":[],"count":"0","pages":0}` }, nil)
	scenes, errs, _ := walk(t, ts, scraper.ListOpts{Workers: 1})
	if len(scenes) != 0 || len(errs) == 0 {
		t.Errorf("scenes=%d errs=%v, want an error", len(scenes), errs)
	}
}

func TestListingFailureIsReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "down", http.StatusNotFound) }))
	defer ts.Close()
	scenes, errs, _ := walk(t, &walkServer{Server: ts}, scraper.ListOpts{Workers: 1})
	if len(scenes) != 0 || len(errs) == 0 {
		t.Errorf("scenes=%d errs=%v, want an error", len(scenes), errs)
	}
}
