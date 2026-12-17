package kvssitemaputil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

func smPage(ids ...string) string {
	var sb strings.Builder
	sb.WriteString(`<urlset xmlns:video="http://www.google.com/schemas/sitemap-video/1.1">`)
	for _, id := range ids {
		loc := "https://x.test/videos/" + id + "/t/"
		if id == "" {
			loc = "https://x.test/other/"
		}
		fmt.Fprintf(&sb, `<url><loc>%s</loc><video:video><video:title>T%s</video:title></video:video></url>`, loc, id)
	}
	sb.WriteString(`</urlset>`)
	return sb.String()
}

type outcome struct {
	scenes  []scraper.SceneResult
	errs    []error
	kinds   []scraper.ResultKind
	stopped bool
}

func run(t *testing.T, s *Scraper, url string, opts scraper.ListOpts) outcome {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, url, opts)
	if err != nil {
		t.Fatal(err)
	}
	var o outcome
	for r := range ch {
		o.kinds = append(o.kinds, r.Kind)
		switch r.Kind {
		case scraper.KindScene:
			o.scenes = append(o.scenes, r)
		case scraper.KindError:
			o.errs = append(o.errs, r.Err)
		case scraper.KindStoppedEarly:
			o.stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not finish before the deadline")
	}
	return o
}

func TestKnownSceneAskedBySiteIDAndNeverFetched(t *testing.T) {
	var detail atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sitemap") {
			_, _ = fmt.Fprint(w, smPage("1", "2", "3"))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/videos/1/") {
			t.Error("detail requested for a known scene")
		}
		detail.Add(1)
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))
	s.Client = srv.Client()
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "barbisinclair", ID: "1"}: true}}
	o := run(t, s, srv.URL, opts)
	if len(o.scenes) != 2 || !o.stopped {
		t.Fatalf("scenes=%d stopped=%v", len(o.scenes), o.stopped)
	}
	if o.kinds[len(o.kinds)-1] != scraper.KindStoppedEarly {
		t.Errorf("StoppedEarly must follow the last scene: %v", o.kinds)
	}
}

func TestFailedDetailKeepsSceneMarked(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sitemap") {
			_, _ = fmt.Fprint(w, smPage("1"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))
	s.Client = srv.Client()
	o := run(t, s, srv.URL, scraper.ListOpts{})
	if len(o.scenes) != 1 || !o.scenes[0].Scene.DetailMissing || o.scenes[0].Err == nil {
		t.Fatalf("want one scene marked detailMissing with an error, got %+v", o.scenes)
	}
	if o.scenes[0].Scene.Title != "T1" {
		t.Errorf("listing fields lost: %q", o.scenes[0].Scene.Title)
	}
}

func TestPanicInDetailIsContained(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sitemap") {
			_, _ = fmt.Fprint(w, smPage("1", "2"))
			return
		}
		_, _ = fmt.Fprint(w, "<html></html>")
	}))
	defer srv.Close()
	cfg := testConfig(srv.URL)
	cfg.PerformerRe = nil
	s := New(cfg)
	s.Client = srv.Client()
	o := run(t, s, srv.URL, scraper.ListOpts{})
	if len(o.scenes) != 2 || !o.scenes[0].Scene.DetailMissing {
		t.Fatalf("scenes = %+v", o.scenes)
	}
}

func TestClampedSitemapPageEndsWalk(t *testing.T) {
	ids := make([]string, sitemapPageSize)
	for i := range ids {
		ids[i] = strconv.Itoa(i + 1)
	}
	var pages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		_, _ = fmt.Fprint(w, smPage(ids...))
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))
	s.Client = srv.Client()
	known := map[string]bool{}
	for _, id := range ids {
		known[id] = true
	}
	run(t, s, srv.URL, scraper.ListOpts{KnownIDs: known})
	if pages.Load() > 2 {
		t.Errorf("requested %d sitemap pages", pages.Load())
	}
}

func TestSitemapEndJudgedOnRawEntries(t *testing.T) {
	var page1 []string
	for i := 0; i < sitemapPageSize; i++ {
		id := ""
		if i < 3 {
			id = strconv.Itoa(i + 1)
		}
		page1 = append(page1, id)
	}
	var page2Asked atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Query().Get("from_links_videos") {
		case "1":
			_, _ = fmt.Fprint(w, smPage(page1...))
		case "2":
			page2Asked.Store(true)
			_, _ = fmt.Fprint(w, smPage("4"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))
	s.Client = srv.Client()
	known := map[string]bool{"1": true, "2": true, "3": true, "4": true}
	run(t, s, srv.URL, scraper.ListOpts{KnownIDs: known})
	if !page2Asked.Load() {
		t.Error("a full raw page with unparsed entries must not end the walk")
	}
}

func TestFilterPageWithoutListIsAnError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/sitemap") {
			_, _ = fmt.Fprint(w, smPage("1"))
			return
		}
		_, _ = fmt.Fprint(w, "<html>changed markup</html>")
	}))
	defer srv.Close()
	s := New(testConfig(srv.URL))
	s.Client = srv.Client()
	o := run(t, s, srv.URL+"/models/x/", scraper.ListOpts{})
	if len(o.errs) == 0 {
		t.Error("a filter page without the video list ended the walk silently")
	}
}
