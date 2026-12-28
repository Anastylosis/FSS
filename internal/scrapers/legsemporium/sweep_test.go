package legsemporium

import (
	"context"
	"encoding/json"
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

// Every fixture URL points at the test server: the card hrefs carry the
// canonical host as a path segment because the scraper only reads links that
// contain it.
type sweepSrv struct {
	*httptest.Server
	mu       sync.Mutex
	times    []time.Time
	details  atomic.Int32
	foreign  atomic.Int32
	videoHTM string
	photoHTM string

	failDetail bool
}

func newSweepSrv(video, photo string) *sweepSrv {
	s := &sweepSrv{videoHTM: video, photoHTM: photo}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.times = append(s.times, time.Now())
		s.mu.Unlock()
		base := "http://" + r.Host
		switch {
		case r.URL.Path == "/":
			_, _ = fmt.Fprint(w, `<script>this.csrf = "tok"</script>`)
		case r.URL.Path == "/product-category" && r.Method == http.MethodPost:
			_ = r.ParseForm()
			html := s.videoHTM
			if strings.HasSuffix(r.Form.Get("slug"), "/photo") {
				html = s.photoHTM
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"htmlMod": []map[string]string{{"el": ".products-block", "value": strings.ReplaceAll(html, "BASE", base)}},
				"isLast":  true,
			})
		case r.URL.Path == "/product-category":
			_, _ = fmt.Fprintf(w, `<div class="o-cat-item-models"></div><a href="%s/legsemporium.com/product-category/leaf">leaf</a>`, base)
		case strings.HasSuffix(r.URL.Path, "/product-category/leaf"):
			_, _ = fmt.Fprint(w, `<html>leaf</html>`)
		case strings.HasPrefix(r.URL.Path, "/legsemporium.com/product/"):
			s.details.Add(1)
			if s.failDetail {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, `<html>Duration 1:00</html>`)
		default:
			s.foreign.Add(1)
			http.NotFound(w, r)
		}
	}))
	return s
}

func (s *sweepSrv) run(t *testing.T, studio string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	ch, err := newWithBase(s.URL).ListScenes(context.Background(), studio, opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
			if !strings.HasPrefix(r.Scene.URL, s.URL) {
				t.Errorf("scene URL %q leaves the test server", r.Scene.URL)
			}
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return
}

const shotCard = `<div class="o-cat-item e--shot"><a href="BASE/legsemporium.com/product/shot"><img class="a-img" src="/s.jpg"></a></div>`

func TestUnreadablePhotoTabDoesNotFailTheRun(t *testing.T) {
	s := newSweepSrv(card("1", "One", "BASE"), shotCard)
	defer s.Close()
	known := map[scraper.SceneKey]bool{{SiteID: "legsemporium", ID: "1"}: true}
	scenes, errs, stopped := s.run(t, s.URL+"/product-category/leaf", scraper.ListOpts{KnownScenes: known})
	if len(errs) != 0 || len(scenes) != 0 || !stopped {
		t.Errorf("scenes=%d errs=%v stopped=%v, want 0, none, true", len(scenes), errs, stopped)
	}
}

func TestLeafWithNoReadableTabIsAParseError(t *testing.T) {
	s := newSweepSrv(shotCard, shotCard)
	defer s.Close()
	_, errs, _ := s.run(t, s.URL+"/product-category/leaf", scraper.ListOpts{})
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}

func TestEveryRequestIsPaced(t *testing.T) {
	s := newSweepSrv(card("1", "One", "BASE"), card("2", "Two", "BASE"))
	defer s.Close()
	const delay = 80 * time.Millisecond
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	ch, _ := newWithBase(s.URL).ListScenes(ctx, s.URL+"/product-category/leaf", scraper.ListOpts{Workers: 1, Delay: delay})
	for range ch {
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.times) < 6 {
		t.Fatalf("only %d requests", len(s.times))
	}
	for i := 1; i < len(s.times); i++ {
		if at := s.times[i].Sub(start); at < time.Duration(i)*delay-delay/10 {
			t.Errorf("request %d came %v after the start, want at least %v", i+1, at, time.Duration(i)*delay)
		}
	}
}

func TestDetailPanicBecomesAnError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer ts.Close()
	sess := &session{client: nil, base: ts.URL}
	_, err := safeDetail(context.Background(), sess, productEntry{id: "1", title: "T", url: ts.URL + "/p"}, ts.URL)
	if err == nil {
		t.Error("a panicking detail fetch returned no error")
	}
}

func TestFailedDetailWithoutTitleIsOnlyAnError(t *testing.T) {
	s := newSweepSrv(card("1", "", "BASE"), card("1", "", "BASE"))
	defer s.Close()
	s.failDetail = true
	scenes, errs, _ := s.run(t, s.URL+"/product-category/leaf", scraper.ListOpts{Workers: 1})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want 0 and 1", len(scenes), errs)
	}
}

func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	for _, mode := range []string{"/product-category/leaf", ""} {
		s := newSweepSrv(card("1", "One", "BASE")+card("2", "Two", "BASE"), card("3", "Three", "BASE"))
		first, errs, _ := s.run(t, s.URL+mode, scraper.ListOpts{})
		known := map[scraper.SceneKey]bool{}
		for _, r := range first {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
		if len(known) != 3 || len(errs) != 0 {
			t.Fatalf("%q: first run %d scenes, errs %v", mode, len(known), errs)
		}
		s.details.Store(0)
		again, errs, stopped := s.run(t, s.URL+mode, scraper.ListOpts{KnownScenes: known})
		if len(again) != 0 || !stopped || s.details.Load() != 0 || len(errs) != 0 {
			t.Errorf("%q: scenes=%d stopped=%v details=%d errs=%v", mode, len(again), stopped, s.details.Load(), errs)
		}
		if n := s.foreign.Load(); n != 0 {
			t.Errorf("%q: %d unexpected requests", mode, n)
		}
		s.Close()
	}
}

func TestLaterUnreadablePageOfAFilledTabIsAParseError(t *testing.T) {
	ts := legsServer(func(r *http.Request, page string) (string, bool, int, int) {
		if strings.HasSuffix(r.Form.Get("slug"), "/photo") {
			return card("9", "Nine", "BASE"), true, 0, 0
		}
		if page == "1" {
			return card("1", "One", "BASE"), false, 2, 0
		}
		return shotCard, true, 0, 0
	}, 0, nil)
	defer ts.Close()

	var errs []error
	for _, r := range runAll(t, ts, scraper.ListOpts{Workers: 1}) {
		if r.Kind == scraper.KindError {
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error for video page 2", errs)
	}
}
