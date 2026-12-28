package faleno

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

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

func TestFailedDetailSendsOnlyAnError(t *testing.T) {
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		if strings.HasPrefix(req.URL.Path, "/work/") {
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 1, base))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})
	if len(r.scenes) != 0 || len(r.errs) != 1 {
		t.Errorf("scenes = %d, errors = %d, want 0 and 1: the listing gives no title to store", len(r.scenes), len(r.errs))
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

func TestKnownRoundTripEveryMode(t *testing.T) {
	for _, path := range []string{"/work/", "/makers/botan/", "/actress/someone/"} {
		t.Run(path, func(t *testing.T) {
			var details atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				base := "http://" + req.Host
				if strings.HasPrefix(req.URL.Path, "/works/") {
					details.Add(1)
					code, _ := detailPath(req)
					_, _ = fmt.Fprint(w, detailHTML(code, "T "+code, "P", "M"))
					return
				}
				_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1", "fthtd-2"}, 0, base))
			}))
			defer srv.Close()
			s := &Scraper{client: srv.Client(), baseOverride: srv.URL}

			run := func(opts scraper.ListOpts) *walkResults {
				opts.Workers = 1
				ch, _ := s.ListScenes(context.Background(), srv.URL+path, opts)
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
			first := run(scraper.ListOpts{})
			if len(first.scenes) != 2 || len(first.errs) != 0 {
				t.Fatalf("first run: scenes=%d errs=%v", len(first.scenes), first.errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first.scenes {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			before := details.Load()
			again := run(scraper.ListOpts{KnownScenes: known})
			if len(again.scenes) != 0 || len(again.errs) != 0 || !again.stopped || details.Load() != before {
				t.Errorf("second run: scenes=%d errs=%v stopped=%v new detail requests=%d", len(again.scenes), again.errs, again.stopped, details.Load()-before)
			}
		})
	}
}

// Every request takes exactly one pacer slot: three listing pages of stored
// works are three requests, one delay apart.
func TestListingPagesTakeOneSlotEach(t *testing.T) {
	const delay = 80 * time.Millisecond
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		base := "http://" + req.Host
		switch {
		case req.URL.Path == "/work/":
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 3, base))
		case strings.HasSuffix(req.URL.Path, "/2/"):
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-2"}, 3, base))
		default:
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-3"}, 3, base))
		}
	}))
	defer srv.Close()
	s := &Scraper{client: srv.Client(), baseOverride: srv.URL}
	known := map[scraper.SceneKey]bool{}
	for _, c := range []string{"FTHTD-1", "FTHTD-2", "FTHTD-3"} {
		known[scraper.SceneKey{SiteID: "faleno", ID: c}] = true
	}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	ch, _ := s.ListScenes(ctx, srv.URL+"/work/", scraper.ListOpts{Workers: 1, Delay: delay, KnownScenes: known})
	for range ch {
	}
	if len(times) != 3 {
		t.Fatalf("listing requests = %d, want 3", len(times))
	}
	for i := 1; i < len(times); i++ {
		if gap := times[i].Sub(times[i-1]); gap > delay*19/10 {
			t.Errorf("requests %d and %d are %v apart, want about %v", i, i+1, gap, delay)
		}
	}
}

func TestRetryAfterRateLimitTakesItsOwnSlot(t *testing.T) {
	const delay = 80 * time.Millisecond
	var mu sync.Mutex
	var times []time.Time
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		base := "http://" + req.Host
		if strings.HasPrefix(req.URL.Path, "/work/") {
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1"}, 1, base))
			return
		}
		mu.Lock()
		times = append(times, time.Now())
		n := len(times)
		mu.Unlock()
		if n == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = fmt.Fprint(w, detailHTML("fthtd-1", "Title", "P", "M"))
	}))
	defer srv.Close()
	s := &Scraper{client: srv.Client(), baseOverride: srv.URL}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	ch, _ := s.ListScenes(ctx, srv.URL+"/work/", scraper.ListOpts{Workers: 1, Delay: delay})
	for range ch {
	}
	if len(times) != 2 {
		t.Fatalf("detail requests = %d, want 2", len(times))
	}
	if gap := times[1].Sub(times[0]); gap < delay/2 {
		t.Errorf("the retry came %v after the first attempt, want a pacer slot (%v)", gap, delay)
	}
}

func TestListingFailureWithHomepageFallbackIsReported(t *testing.T) {
	r := runWork(t, scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request, base string) {
		switch {
		case strings.HasPrefix(req.URL.Path, "/work/"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasPrefix(req.URL.Path, "/works/"):
			code, _ := detailPath(req)
			_, _ = fmt.Fprint(w, detailHTML(code, "T "+code, "P", "M"))
		default:
			_, _ = fmt.Fprint(w, listingHTMLWithBase([]string{"fthtd-1", "fthtd-2"}, 1, base))
		}
	})
	if len(r.scenes) != 2 || len(r.errs) != 1 {
		t.Errorf("scenes = %d, errors = %d, want 2 and 1", len(r.scenes), len(r.errs))
	}
}
