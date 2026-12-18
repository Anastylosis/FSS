package faleno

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

type walkResults struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

func runWork(t *testing.T, opts scraper.ListOpts, handler func(w http.ResponseWriter, r *http.Request, base string)) *walkResults {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r, "http://"+r.Host)
	}))
	defer srv.Close()
	s := &Scraper{client: srv.Client(), baseOverride: srv.URL}
	opts.Workers = 1
	ch, err := s.ListScenes(context.Background(), srv.URL+"/work/", opts)
	if err != nil {
		t.Fatal(err)
	}
	r := &walkResults{}
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			r.scenes = append(r.scenes, res)
		case scraper.KindError:
			r.errs = append(r.errs, res.Err)
		case scraper.KindStoppedEarly:
			r.stopped = true
		}
	}
	return r
}

func detailPath(r *http.Request) (string, bool) {
	code, ok := strings.CutPrefix(r.URL.Path, "/works/")
	return strings.TrimSuffix(code, "/"), ok
}

func TestLateListingFailureStillFetchesCollectedWorks(t *testing.T) {
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		switch {
		case req.URL.Path == "/work/":
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1", "fthtd-2"}, 3, base))
		case strings.HasPrefix(req.URL.Path, "/work/page/"):
			w.WriteHeader(http.StatusNotFound)
		default:
			code, _ := detailPath(req)
			_, _ = fmt.Fprint(w, detailHTML(code, "T "+code, "P", "M"))
		}
	})
	if len(r.scenes) != 2 || len(r.errs) != 1 {
		t.Errorf("scenes = %d, errors = %d, want 2 and 1", len(r.scenes), len(r.errs))
	}
}

func TestKnownWorkIsSkippedByItsSiteID(t *testing.T) {
	var details atomic.Int32
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "faleno", ID: "FTHTD-1"}: true}}
	r := runWork(t, opts, func(w http.ResponseWriter, req *http.Request, base string) {
		if strings.HasPrefix(req.URL.Path, "/work/") {
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1", "fthtd-2"}, 1, base))
			return
		}
		details.Add(1)
		code, _ := detailPath(req)
		_, _ = fmt.Fprint(w, detailHTML(code, "T "+code, "P", "M"))
	})
	if len(r.scenes) != 1 || details.Load() != 1 || !r.stopped {
		t.Errorf("scenes = %d, detail requests = %d, stopped = %v, want 1, 1, true", len(r.scenes), details.Load(), r.stopped)
	}
}

func TestFailedDetailKeepsTheWorkMarked(t *testing.T) {
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		if strings.HasPrefix(req.URL.Path, "/work/") {
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 1, base))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})
	if len(r.scenes) != 1 || len(r.errs) != 0 {
		t.Fatalf("scenes = %d, separate errors = %d, want 1 and 0", len(r.scenes), len(r.errs))
	}
	sc := r.scenes[0]
	if sc.Err == nil || !sc.Scene.DetailMissing || sc.Scene.ID != "FTHTD-1" || sc.Scene.URL == "" || sc.Scene.SiteID != "faleno" {
		t.Errorf("scene = %+v err = %v", sc.Scene, sc.Err)
	}
}

func TestRateLimitedDetailIsRetried(t *testing.T) {
	var hits atomic.Int32
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		if strings.HasPrefix(req.URL.Path, "/work/") {
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 1, base))
			return
		}
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, detailHTML("fthtd-1", "Title", "P", "M"))
	})
	if len(r.scenes) != 1 || r.scenes[0].Err != nil || r.scenes[0].Scene.Title != "Title" {
		t.Errorf("scenes = %+v, want one complete scene after the 429", r.scenes)
	}
}

func TestUnparseableDateIsReported(t *testing.T) {
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		if strings.HasPrefix(req.URL.Path, "/work/") {
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 1, base))
			return
		}
		_, _ = fmt.Fprint(w, strings.Replace(detailHTML("fthtd-1", "Title", "P", "M"), "2024/6/1", "June 2024", 1))
	})
	if len(r.scenes) != 1 || len(r.errs) != 1 || scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("scenes = %d, errors = %v, want the scene plus one parse error", len(r.scenes), r.errs)
	}
}

func TestClampedListingEnds(t *testing.T) {
	var listing atomic.Int32
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		if strings.HasPrefix(req.URL.Path, "/work/") {
			listing.Add(1)
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 0, base))
			return
		}
		_, _ = fmt.Fprint(w, detailHTML("fthtd-1", "Title", "P", "M"))
	})
	if len(r.scenes) != 1 || listing.Load() > 2 {
		t.Errorf("scenes = %d, listing requests = %d, want 1 and at most 2", len(r.scenes), listing.Load())
	}
}

func TestEmptyListingIsAParseError(t *testing.T) {
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, _ *http.Request, _ string) {
		_, _ = fmt.Fprint(w, "<html></html>")
	})
	if len(r.errs) != 1 || scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("errors = %v, want one parse error", r.errs)
	}
}
