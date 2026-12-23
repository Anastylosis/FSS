package carnalplus

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/scraper"
)

type walked struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

func walk(t *testing.T, variant Variant, handler http.HandlerFunc, opts scraper.ListOpts) walked {
	t.Helper()
	ts := httptest.NewServer(handler)
	defer ts.Close()
	s := New(SiteConfig{ID: "test", SiteBase: ts.URL, Variant: variant, MatchRe: regexp.MustCompile(`.*`)})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	ch, err := s.ListScenes(ctx, ts.URL+"/", opts)
	if err != nil {
		t.Fatal(err)
	}
	var w walked
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			w.scenes = append(w.scenes, r)
		case scraper.KindError:
			w.errs = append(w.errs, r.Err)
		case scraper.KindStoppedEarly:
			w.stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return w
}

func TestNATSEmptyFirstPageIsAnError(t *testing.T) {
	w := walk(t, VariantNATS, func(rw http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(rw, "<html><body>Service unavailable</body></html>")
	}, scraper.ListOpts{})
	if len(w.scenes) != 0 || len(w.errs) != 1 || scraper.Classify(w.errs[0]) != scraper.FailureParse {
		t.Errorf("scenes = %d, errors = %v; want one parse error", len(w.scenes), w.errs)
	}
}

func TestGridEmptyFirstPageIsAnError(t *testing.T) {
	w := walk(t, VariantGrid, func(rw http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(rw, "<html><body>Just a moment...</body></html>")
	}, scraper.ListOpts{})
	if len(w.scenes) != 0 || len(w.errs) != 1 {
		t.Errorf("scenes = %d, errors = %v; want one error", len(w.scenes), w.errs)
	}
}

// A NATS page that loses its cards while the site links further pages is a
// failed page, not the end of the listing.
func TestNATSEmptyMiddlePageIsAnError(t *testing.T) {
	w := walk(t, VariantNATS, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/categories/movies_1_d.html" {
			_, _ = fmt.Fprint(rw, natsListingHTML)
			return
		}
		_, _ = fmt.Fprint(rw, "<html></html>")
	}, scraper.ListOpts{})
	if len(w.scenes) != 2 || len(w.errs) != 1 {
		t.Errorf("scenes = %d, errors = %v; want 2 scenes and one error for page 2", len(w.scenes), w.errs)
	}
}

func TestNATSLastPageEndsQuietly(t *testing.T) {
	w := walk(t, VariantNATS, func(rw http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/categories/movies_1_d.html" {
			_, _ = fmt.Fprint(rw, strings.NewReplacer("movies_5_d.html", "movies_1_d.html", "movies_2_d.html", "movies_1_d.html").Replace(natsListingHTML))
			return
		}
		if r.URL.Path == "/categories/movies_2_d.html" {
			_, _ = fmt.Fprint(rw, "<html></html>")
		}
	}, scraper.ListOpts{})
	if len(w.errs) != 0 {
		t.Errorf("errors = %v; an empty page past the last linked page is the end", w.errs)
	}
}

func TestWordPressNonArrayIsAParseError(t *testing.T) {
	w := walk(t, VariantWordPress, func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(rw, `{"code":"rest_error","message":"x"}`)
	}, scraper.ListOpts{})
	if len(w.scenes) != 0 || len(w.errs) != 1 || scraper.Classify(w.errs[0]) != scraper.FailureParse {
		t.Errorf("scenes = %d, errors = %v; want one parse error", len(w.scenes), w.errs)
	}
}

func TestWordPressEmptyFirstPageIsAnError(t *testing.T) {
	w := walk(t, VariantWordPress, func(rw http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(rw, `[]`)
	}, scraper.ListOpts{})
	if len(w.errs) != 1 {
		t.Errorf("errors = %v, want one", w.errs)
	}
}

func TestGridKnownSceneIsNotFetchedAndStops(t *testing.T) {
	var detailHits atomic.Int32
	w := walk(t, VariantGrid, func(rw http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/videos/") {
			detailHits.Add(1)
			_, _ = fmt.Fprint(rw, "<html></html>")
			return
		}
		_, _ = fmt.Fprint(rw, gridListingHTML)
	}, scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "test", ID: "72591"}: true}})
	if !w.stopped {
		t.Error("a stored scene must end the walk")
	}
	if detailHits.Load() != 1 {
		t.Errorf("detail fetches = %d, want 1 (the stored scene costs none)", detailHits.Load())
	}
	for _, r := range w.scenes {
		if r.Scene.ID == "72591" {
			t.Error("the stored scene was emitted")
		}
	}
}

func TestPortalEmptyLaterPageIsAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/videos/") || r.URL.Query().Get("page") != "" {
			_, _ = fmt.Fprint(rw, "<html></html>")
			return
		}
		_, _ = fmt.Fprint(rw, gridListingHTML)
	}))
	defer ts.Close()
	s := New(SiteConfig{ID: "test", SiteBase: ts.URL, Variant: VariantGrid})
	ch, _ := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{})
	var scenes, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 2 || errs != 1 {
		t.Errorf("scenes = %d, errors = %d; want 2 scenes and one error for the empty page 2", scenes, errs)
	}
}

func TestFilteredURLRequestsADifferentFirstPage(t *testing.T) {
	cfg := func(filter string) SiteConfig {
		return SiteConfig{ID: "jockpack", Variant: VariantGrid, ListPath: "/videos", SiteFilter: filter, MatchRe: regexp.MustCompile(`.*`)}
	}
	for _, tc := range []struct {
		name, studio, want string
		cfg                SiteConfig
	}{
		{"main", "/", "/videos", cfg("")},
		{"site filter", "/videos?site=hungfuckers", "/videos?site=hungfuckers", cfg("")},
		{"fixed brand", "/videos?site=studloads", "/videos?site=studloads", cfg("studloads")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var first atomic.Value
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				first.CompareAndSwap(nil, r.URL.RequestURI())
				_, _ = fmt.Fprint(w, "<html></html>")
			}))
			defer ts.Close()
			c := tc.cfg
			c.SiteBase = ts.URL
			ch, _ := New(c).ListScenes(context.Background(), ts.URL+tc.studio, scraper.ListOpts{})
			for range ch {
			}
			if got, _ := first.Load().(string); got != tc.want {
				t.Errorf("first request %q, want %q", got, tc.want)
			}
		})
	}
}
