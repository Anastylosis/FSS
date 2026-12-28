package materiall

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

type timeline struct {
	mu    sync.Mutex
	paths []string
	times []time.Time
}

func (l *timeline) add(r *http.Request) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.paths = append(l.paths, r.URL.Path+"?"+r.URL.RawQuery)
	l.times = append(l.times, time.Now())
}

func (l *timeline) count(sub string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, p := range l.paths {
		if strings.Contains(p, sub) {
			n++
		}
	}
	return n
}

// twoTagPageServer reports two tag pages and one works page of two works.
func twoTagPageServer(t *testing.T, log *timeline) {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		log.add(r)
		switch {
		case strings.HasPrefix(r.URL.Path, "/works/"):
			_, _ = w.Write([]byte("<html></html>"))
		case strings.Contains(r.URL.RawQuery, "wp/v2/tags"):
			w.Header().Set("X-WP-TotalPages", "2")
			var b strings.Builder
			b.WriteString("[")
			for i := 0; i < 100; i++ {
				if i > 0 {
					b.WriteString(",")
				}
				_, _ = fmt.Fprintf(&b, `{"id":%d,"name":"t%d"}`, i, i)
			}
			b.WriteString("]")
			_, _ = w.Write([]byte(b.String()))
		case strings.Contains(r.URL.RawQuery, "wp/v2/works"):
			_, _ = w.Write([]byte(`[` +
				`{"id":1,"date_gmt":"2026-03-26T02:36:26","slug":"a-1","link":"` + srv.URL + `/works/a-1/","title":{"rendered":"A"},"tags":[]},` +
				`{"id":2,"date_gmt":"2026-03-25T02:36:26","slug":"b-2","link":"` + srv.URL + `/works/b-2/","title":{"rendered":"B"},"tags":[]}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = old })
}

func collect(ctx context.Context, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs, stopped int) {
	ch, _ := New().ListScenes(ctx, "https://materiall.jp/", opts)
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs++
		case scraper.KindStoppedEarly:
			stopped++
		}
	}
	return
}

func TestTagPagesArePaced(t *testing.T) {
	log := &timeline{}
	twoTagPageServer(t, log)
	const delay = 60 * time.Millisecond
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))
	start := time.Now()
	collect(ctx, scraper.ListOpts{Delay: delay})
	log.mu.Lock()
	defer log.mu.Unlock()
	if len(log.times) < 4 {
		t.Fatalf("only %d requests: %v", len(log.times), log.paths)
	}
	for i := 1; i < len(log.times); i++ {
		if at := log.times[i].Sub(start); at < time.Duration(i)*delay-delay/10 {
			t.Errorf("request %d (%s) came %v after the start, want at least %v", i, log.paths[i], at, time.Duration(i)*delay)
		}
	}
}

func TestKnownScenesRoundTrip(t *testing.T) {
	log := &timeline{}
	twoTagPageServer(t, log)
	first, errs, _ := collect(context.Background(), scraper.ListOpts{})
	if len(first) != 2 || errs != 0 {
		t.Fatalf("first run: %d scenes, %d errors", len(first), errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	before := log.count("/works/")
	again, errs, stopped := collect(context.Background(), scraper.ListOpts{KnownScenes: known})
	if len(again) != 0 || errs != 0 || stopped != 1 {
		t.Errorf("second run: %d scenes, %d errors, %d StoppedEarly; want 0, 0, 1", len(again), errs, stopped)
	}
	if n := log.count("/works/") - before; n != 0 {
		t.Errorf("%d detail requests on an all-known run", n)
	}
}
