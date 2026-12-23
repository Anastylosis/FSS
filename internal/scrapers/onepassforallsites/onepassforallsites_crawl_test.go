package onepassforallsites

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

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

func TestKnownFirstCardKeepsTheRestAndCostsNoDetail(t *testing.T) {
	var knownFetched atomic.Bool
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/episode/") {
			var id int
			_, _ = fmt.Sscanf(r.URL.Path, "/episode/%d/", &id)
			if id == 3 {
				knownFetched.Store(true)
			}
			_, _ = fmt.Fprintf(w, detailTpl, id, id, id, id)
			return
		}
		_, _ = fmt.Fprint(w, buildListingPage(ts.URL, []int{3, 2, 1}))
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{
		Workers:     1,
		KnownIDs:    map[string]bool{"3": true},
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "3"}: true},
	})
	scenes, errs, stopped := drain(ch)
	if len(errs) != 0 || len(scenes) != 2 || !stopped {
		t.Errorf("scenes=%d errs=%v stopped=%v, want 2 scenes", len(scenes), errs, stopped)
	}
	if knownFetched.Load() {
		t.Error("detail requested for a known scene")
	}
}

func TestFailedDetailKeepsTheScene(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/episode/") {
			var id int
			_, _ = fmt.Sscanf(r.URL.Path, "/episode/%d/", &id)
			if id == 2 {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprintf(w, detailTpl, id, id, id, id)
			return
		}
		_, _ = fmt.Fprint(w, buildListingPage(ts.URL, []int{2, 1}))
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(errs) != 0 || len(scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no separate error", len(scenes), errs)
	}
	for _, r := range scenes {
		failed := r.Scene.ID == "2"
		if r.Scene.DetailMissing != failed || (r.Err != nil) != failed {
			t.Errorf("%s: DetailMissing=%v err=%v", r.Scene.ID, r.Scene.DetailMissing, r.Err)
		}
		if failed && (r.Scene.Title == "" || len(r.Scene.Performers) != 1 || r.Scene.Description == "") {
			t.Errorf("failed scene lost its listing fields: %+v", r.Scene)
		}
	}
}

func TestEmptyFirstPageIsAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, "<html>redesign</html>")
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{})
	_, errs, _ := drain(ch)
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}

func TestUnreadableDateIsReported(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/episode/") {
			_, _ = fmt.Fprintf(w, detailTpl, 1, 1, 1, 1)
			return
		}
		_, _ = fmt.Fprint(w, strings.ReplaceAll(buildListingPage(ts.URL, []int{1}), "15 Jan 2026", "45 Jan 2026"))
	}))
	defer ts.Close()
	s := New()
	s.base = ts.URL

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(scenes) != 1 || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("scenes=%d errs=%v, want the scene plus one parse error", len(scenes), errs)
	}
}

type rewriteTransport struct{ target *url.URL }

func (rt rewriteTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = rt.target.Scheme, rt.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

// The hub and each child domain are separate listings with their own first page.
func TestChildDomainRequestsADifferentFirstPage(t *testing.T) {
	for _, tc := range []struct{ studio, want string }{
		{"https://1passforallsites.com/", "/scenes?page=1&site=0"},
		{"https://oldgoesyoung.com/", "/?page=1"},
	} {
		var first atomic.Value
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			first.CompareAndSwap(nil, r.URL.RequestURI())
			_, _ = fmt.Fprint(w, "<html></html>")
		}))
		u, _ := url.Parse(ts.URL)
		s := New()
		s.client = &http.Client{Transport: rewriteTransport{u}}
		ch, _ := s.ListScenes(context.Background(), tc.studio, scraper.ListOpts{Workers: 1})
		drain(ch)
		ts.Close()
		if got, _ := first.Load().(string); got != tc.want {
			t.Errorf("%s: first request %q, want %q", tc.studio, got, tc.want)
		}
	}
}
