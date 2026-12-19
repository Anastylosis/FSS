package dirtycinema

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

const listJSON = `[
{"id":1,"date_gmt":"2026-11-14T18:12:50","link":"LINK/a/","title":{"rendered":"A"},"content":{"rendered":""}},
{"id":2,"date_gmt":"2026-11-13T18:12:50","link":"LINK/b/","title":{"rendered":"B"},"content":{"rendered":""}}]`

func serve(list string, detailOK bool, hits *[]string) *httptest.Server {
	var mu sync.Mutex
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/wp-json/wp/v2/videos" {
			w.Header().Set("X-WP-Total", "2")
			w.Header().Set("X-WP-TotalPages", "1")
			_, _ = w.Write([]byte(strings.ReplaceAll(list, "LINK", srv.URL)))
			return
		}
		mu.Lock()
		*hits = append(*hits, r.URL.Path)
		mu.Unlock()
		if detailOK {
			_, _ = w.Write([]byte("<html></html>"))
			return
		}
		http.Error(w, "no", http.StatusNotFound)
	}))
	return srv
}

func run(t *testing.T, srv *httptest.Server, opts scraper.ListOpts) (got []scraper.SceneResult) {
	t.Helper()
	s := New(sites[1])
	s.base = srv.URL
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://milfuckd.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		got = append(got, r)
	}
	return got
}

func count(got []scraper.SceneResult, k scraper.ResultKind) (n int) {
	for _, r := range got {
		if r.Kind == k {
			n++
		}
	}
	return n
}

func TestFailedDetailKeepsOneMarkedScene(t *testing.T) {
	var hits []string
	srv := serve(listJSON, false, &hits)
	defer srv.Close()
	got := run(t, srv, scraper.ListOpts{})
	if count(got, scraper.KindScene) != 2 || count(got, scraper.KindError) != 0 {
		t.Fatalf("results = %+v", got)
	}
	for _, r := range got {
		if r.Kind == scraper.KindScene && (!r.Scene.DetailMissing || r.Err == nil) {
			t.Errorf("scene %s not marked", r.Scene.ID)
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits []string
	srv := serve(listJSON, true, &hits)
	defer srv.Close()
	got := run(t, srv, scraper.ListOpts{KnownIDs: map[string]bool{"1": true}})
	if count(got, scraper.KindScene) != 1 || count(got, scraper.KindStoppedEarly) != 1 {
		t.Errorf("results = %+v", got)
	}
	if strings.Contains(strings.Join(hits, ","), "/a/") {
		t.Errorf("detail fetched for known scene: %v", hits)
	}
}

func TestUnparsableDateIsReported(t *testing.T) {
	var hits []string
	srv := serve(strings.Replace(listJSON, "2026-11-14T18:12:50", "yesterday", 1), true, &hits)
	defer srv.Close()
	got := run(t, srv, scraper.ListOpts{})
	if count(got, scraper.KindScene) != 2 || count(got, scraper.KindError) != 1 {
		t.Errorf("want 2 scenes and one error, got %+v", got)
	}
}

func TestUnparsableDateKeepsSceneComplete(t *testing.T) {
	var hits []string
	srv := serve(strings.Replace(listJSON, "2026-11-14T18:12:50", "yesterday", 1), true, &hits)
	defer srv.Close()
	for _, r := range run(t, srv, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene && r.Scene.DetailMissing {
			t.Errorf("scene %s marked detailMissing for a bad date", r.Scene.ID)
		}
	}
}

func TestEmptyFirstPageIsParseError(t *testing.T) {
	var hits []string
	srv := serve(`[]`, true, &hits)
	defer srv.Close()
	got := run(t, srv, scraper.ListOpts{})
	if count(got, scraper.KindScene) != 0 || count(got, scraper.KindError) != 1 {
		t.Errorf("results = %+v", got)
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	var hits []string
	srv := serve(listJSON, true, &hits)
	defer srv.Close()
	known := map[scraper.SceneKey]bool{}
	for _, r := range run(t, srv, scraper.ListOpts{}) {
		if r.Kind == scraper.KindScene {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
	}
	hits = nil
	got := run(t, srv, scraper.ListOpts{KnownScenes: known})
	if len(known) != 2 || count(got, scraper.KindScene) != 0 || count(got, scraper.KindStoppedEarly) != 1 || len(hits) != 0 {
		t.Errorf("known=%d results=%+v hits=%v", len(known), got, hits)
	}
}
