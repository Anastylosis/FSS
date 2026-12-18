package nakednews

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func run(t *testing.T, url string, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	opts.Delay = time.Millisecond
	ch, err := New().ListScenes(context.Background(), url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

// A known scene ahead of an unknown one on the same page must not hide the
// unknown one, and its detail is never fetched.
func TestKnownSceneFinishesPage(t *testing.T) {
	var detailCalls atomic.Int32
	h := testHandler(sampleItems(), sampleDetail())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/programSegment/100") {
			detailCalls.Add(1)
		}
		h(w, r)
	}))
	defer ts.Close()

	known := map[scraper.SceneKey]bool{{SiteID: "nakednews", ID: "100"}: true}
	var ids []string
	stopped := false
	for _, r := range run(t, ts.URL+"/archives", scraper.ListOpts{KnownScenes: known}) {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || ids[0] != "200" || !stopped {
		t.Errorf("ids = %v stopped = %v, want [200] and StoppedEarly", ids, stopped)
	}
	if detailCalls.Load() != 0 {
		t.Error("detail of a known scene was fetched")
	}
}

func TestFailedDetailKeepsListingScene(t *testing.T) {
	h := testHandler(sampleItems(), sampleDetail())
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/rest/v1/program/programSegment/") {
			http.Error(w, "boom", http.StatusNotFound)
			return
		}
		h(w, r)
	}))
	defer ts.Close()

	n := 0
	for _, r := range run(t, ts.URL+"/archives", scraper.ListOpts{}) {
		if r.Kind != scraper.KindScene {
			continue
		}
		n++
		if !r.Scene.DetailMissing || r.Err == nil || r.Scene.Title == "" {
			t.Errorf("scene %+v err %v, want a marked listing scene", r.Scene, r.Err)
		}
	}
	if n != 2 {
		t.Errorf("got %d scenes, want 2", n)
	}
}

// A full page of entries without an ID is not the end of the listing.
func TestWalkContinuesPastFilteredPage(t *testing.T) {
	blank := make([]listItem, pageSize)
	last := []listItem{{ProgramSegmentID: 7, Title: "Seven", Slug: "s-w7"}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/rest/v1/program/programSegment/") {
			_, _ = fmt.Fprint(w, mustJSON(detail{}))
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = fmt.Fprint(w, mustJSON(listResponse{Segments: last}))
			return
		}
		_, _ = fmt.Fprint(w, mustJSON(listResponse{Segments: blank}))
	}))
	defer ts.Close()

	for _, r := range run(t, ts.URL+"/archives", scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene && r.Scene.ID == "7" {
			return
		}
	}
	t.Error("page 2 was never reached")
}
