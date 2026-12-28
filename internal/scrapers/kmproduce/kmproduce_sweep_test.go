package kmproduce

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

type tourStub struct {
	*httptest.Server
	mu      sync.Mutex
	details map[string]int
	times   []time.Time
}

// newTourStub serves works-vr and works-sell (single page each), a tag page
// and the actress page, and a detail page per code.
func newTourStub(t *testing.T, vr, sell []string) *tourStub {
	t.Helper()
	st := &tourStub{details: map[string]int{}}
	st.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		st.times = append(st.times, time.Now())
		st.mu.Unlock()
		switch {
		case r.URL.Path == "/works-vr/":
			_, _ = fmt.Fprint(w, listingPageHTML(vr, len(vr), false))
		case r.URL.Path == "/works-sell/":
			_, _ = fmt.Fprint(w, listingPageHTML(sell, len(sell), false))
		case r.URL.Path == "/works/tag/x/", r.URL.Path == "/nanase_alice":
			_, _ = fmt.Fprint(w, listingPageHTML(vr, len(vr), false))
		case strings.HasPrefix(r.URL.Path, "/works/"):
			code := strings.TrimPrefix(r.URL.Path, "/works/")
			st.mu.Lock()
			st.details[code]++
			st.mu.Unlock()
			_, _ = fmt.Fprint(w, detailPageHTML(code, "T "+code, "", nil, "", nil, 1, "2026/1/1", 1))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(st.Close)
	return st
}

func (st *tourStub) detailTotal() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	n := 0
	for _, c := range st.details {
		n += c
	}
	return n
}

func TestWorkListedInBothListsIsNotAParseError(t *testing.T) {
	st := newTourStub(t, []string{"vrkm-1", "vrkm-2"}, []string{"vrkm-1", "vrkm-2"})
	s := &Scraper{client: st.Client()}

	ch, _ := s.ListScenes(context.Background(), st.URL, scraper.ListOpts{Workers: 1})
	scenes, errs, _ := drain(ch)
	if len(errs) != 0 || len(scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no error", len(scenes), errs)
	}
	for code, n := range st.details {
		if n != 1 {
			t.Errorf("%s fetched %d times, want once", code, n)
		}
	}
}

func TestKnownRoundTripEveryMode(t *testing.T) {
	for _, mode := range []struct{ name, path string }{
		{"both catalogues", ""},
		{"vr", "/works-vr/"},
		{"sell", "/works-sell/"},
		{"tag", "/works/tag/x/"},
		{"actress", "/nanase_alice"},
	} {
		t.Run(mode.name, func(t *testing.T) {
			st := newTourStub(t, []string{"vrkm-1", "vrkm-2"}, []string{"vrkm-2", "vrkm-3"})
			s := &Scraper{client: st.Client()}

			ch, _ := s.ListScenes(context.Background(), st.URL+mode.path, scraper.ListOpts{Workers: 1})
			first, errs, _ := drain(ch)
			if len(errs) != 0 || len(first) == 0 {
				t.Fatalf("first run: scenes=%d errs=%v", len(first), errs)
			}
			known := map[scraper.SceneKey]bool{}
			for _, r := range first {
				known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
			}
			before := st.detailTotal()

			ch, _ = s.ListScenes(context.Background(), st.URL+mode.path, scraper.ListOpts{Workers: 1, KnownScenes: known})
			again, errs, stopped := drain(ch)
			if len(again) != 0 || len(errs) != 0 || !stopped {
				t.Errorf("second run: scenes=%d errs=%v stopped=%v, want 0, none, true", len(again), errs, stopped)
			}
			if got := st.detailTotal() - before; got != 0 {
				t.Errorf("second run made %d detail requests", got)
			}
		})
	}
}

func TestSecondListWaitsForItsFirstRequestSlot(t *testing.T) {
	const delay = 60 * time.Millisecond
	st := newTourStub(t, []string{"vrkm-1"}, []string{"vrkm-9"})
	s := &Scraper{client: st.Client()}
	ctx := scraper.WithPacer(context.Background(), scraper.NewPacer(delay))

	start := time.Now()
	ch, _ := s.ListScenes(ctx, st.URL, scraper.ListOpts{Workers: 1, Delay: delay})
	if _, errs, _ := drain(ch); len(errs) != 0 {
		t.Fatal(errs)
	}
	for i := 1; i < len(st.times); i++ {
		if at := st.times[i].Sub(start); at < time.Duration(i)*delay-delay/10 {
			t.Errorf("request %d came %v after the start, want at least %v", i+1, at, time.Duration(i)*delay)
		}
	}
}
