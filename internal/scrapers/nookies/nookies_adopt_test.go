package nookies

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

type recorder struct {
	mu   sync.Mutex
	hits []string
}

func (r *recorder) add(p string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.hits = append(r.hits, p)
}

func (r *recorder) has(p string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, h := range r.hits {
		if h == p {
			return true
		}
	}
	return false
}

func oldCMSServer(rec *recorder, listPath string, detail404 map[string]bool) *httptest.Server {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r.URL.Path)
		switch r.URL.Path {
		case listPath:
			if r.URL.Query().Get("page") != "" {
				return
			}
			_, _ = fmt.Fprint(w, testListingWithBase(ts.URL))
		case "/video/3439/desiree-edens-milk-cookies":
			if detail404["3439"] {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, testDetailPage1)
		case "/video/3438/mia-river-makes-him-rain-cum":
			_, _ = fmt.Fprint(w, testDetailPage2)
		default:
			http.NotFound(w, r)
		}
	}))
	return ts
}

func drain(ch <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

// The known scene is the first card: the page is finished, the scene behind it
// is sent, and the known one costs no detail request.
func TestModelPageKnownFirstCardKeepsTheRest(t *testing.T) {
	rec := &recorder{}
	ts := oldCMSServer(rec, "/model/x", nil)
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	ch, err := s.ListScenes(context.Background(), ts.URL+"/model/x", scraper.ListOpts{KnownIDs: map[string]bool{"3439": true}})
	if err != nil {
		t.Fatal(err)
	}
	scenes, errs, stopped := drain(ch)
	if len(errs) != 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 1 || scenes[0].Scene.ID != "3438" {
		t.Fatalf("scenes = %+v, want only 3438", scenes)
	}
	if !stopped {
		t.Error("want StoppedEarly")
	}
	if rec.has("/video/3439/desiree-edens-milk-cookies") {
		t.Error("detail requested for a known scene")
	}
}

func TestKnownLookupUsesTheStoredSiteID(t *testing.T) {
	rec := &recorder{}
	ts := oldCMSServer(rec, "/videos", nil)
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	// 3439 is stored under its sub-site, gilfaf.
	opts := scraper.ListOpts{
		KnownIDs:    map[string]bool{"3439": true},
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "gilfaf", ID: "3439"}: true},
	}
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/videos", opts)
	scenes, _, stopped := drain(ch)
	if !stopped || len(scenes) != 1 || rec.has("/video/3439/desiree-edens-milk-cookies") {
		t.Errorf("stopped=%v scenes=%d, detail fetched=%v", stopped, len(scenes), rec.has("/video/3439/desiree-edens-milk-cookies"))
	}
}

func TestFailedDetailKeepsOneMarkedScene(t *testing.T) {
	rec := &recorder{}
	ts := oldCMSServer(rec, "/videos", map[string]bool{"3439": true})
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/videos", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(errs) != 0 {
		t.Errorf("separate errors %v, want none", errs)
	}
	if len(scenes) != 2 {
		t.Fatalf("scenes = %d, want 2", len(scenes))
	}
	for _, r := range scenes {
		failed := r.Scene.ID == "3439"
		if failed != r.Scene.DetailMissing || failed != (r.Err != nil) {
			t.Errorf("scene %s: DetailMissing=%v Err=%v", r.Scene.ID, r.Scene.DetailMissing, r.Err)
		}
		if failed && r.Scene.Title == "" {
			t.Error("failed scene lost its listing title")
		}
	}
}

func TestEmptyCatalogueIsAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, "<html>redesigned</html>")
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/videos", scraper.ListOpts{})
	_, errs, _ := drain(ch)
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}

	// A model page may be empty.
	ch, _ = s.ListScenes(context.Background(), ts.URL+"/model/x", scraper.ListOpts{})
	if _, errs, _ = drain(ch); len(errs) != 0 {
		t.Errorf("empty model page: errs = %v", errs)
	}
}

func TestUnparsableCardsAreAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, `<div class="video-card"><b>new markup</b></div><!-- End video-card-->`)
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), base: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/site/x", scraper.ListOpts{})
	_, errs, _ := drain(ch)
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}

func TestNewCMSKnownIDsSkipDetailAndStop(t *testing.T) {
	rec := &recorder{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r.URL.Path)
		if id, ok := strings.CutPrefix(r.URL.Path, "/video/"); ok {
			_, _ = fmt.Fprintf(w, `<script type="application/ld+json">{"@type":"VideoObject","name":"Scene %s"}</script>`, id)
			return
		}
		if r.URL.Query().Get("page") == "1" {
			_, _ = fmt.Fprint(w, `<a href="/video/101">x</a><a href="/video/102">x</a><a href="/videos?page=2">2</a>`)
		}
	}))
	defer ts.Close()
	s := New()
	s.client = ts.Client()
	out := make(chan scraper.SceneResult, 32)
	s.runNewCMS(context.Background(), ts.URL+"/videos", "milfaf", scraper.ListOpts{
		Workers:     1,
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "milfaf", ID: "101"}: true},
		KnownIDs:    map[string]bool{"101": true},
	}, out)
	close(out)
	scenes, _, stopped := drain(out)
	if len(scenes) != 1 || scenes[0].Scene.ID != "102" || !stopped {
		t.Errorf("scenes=%v stopped=%v", scenes, stopped)
	}
	if rec.has("/video/101") {
		t.Error("detail requested for a known scene")
	}
}
