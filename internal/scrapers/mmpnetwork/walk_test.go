package mmpnetwork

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

func card(id string, date string) string {
	return fmt.Sprintf(`<div class="scene"><a href="/video/%[1]s/s%[1]s">x</a>`+
		`<div class="sceneInfo"><h3>Scene %[1]s</h3></div><div class="sceneDate">%[2]s</div></div>`, id, date)
}

const pager = `<div class="pagination"><a href="/updates?p=3">3</a></div>`

type walkOut struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

func runWalk(t *testing.T, opts scraper.ListOpts, handler func(w http.ResponseWriter, r *http.Request)) *walkOut {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(handler))
	defer srv.Close()
	s := newFor("povbitch")
	s.base = srv.URL
	opts.Workers = 1
	ch, err := s.ListScenes(context.Background(), "https://povbitch.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	o := &walkOut{}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			o.scenes = append(o.scenes, r)
		case scraper.KindError:
			o.errs = append(o.errs, r.Err)
		case scraper.KindStoppedEarly:
			o.stopped = true
		}
	}
	return o
}

const detailPage = `<h2 class="videoTitle">T</h2><div class="videoDate">Oct 10, 2019</div>`

func TestKnownSceneEndsWalkAfterItsPage(t *testing.T) {
	var details, listing atomic.Int32
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "povbitch", ID: "2"}: true}}
	o := runWalk(t, opts, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/video/") {
			details.Add(1)
			_, _ = w.Write([]byte(detailPage))
			return
		}
		listing.Add(1)
		_, _ = w.Write([]byte(card("1", "Oct 1, 2019") + card("2", "Oct 2, 2019") + card("3", "Oct 3, 2019") + pager))
	})
	if len(o.scenes) != 2 || details.Load() != 2 || listing.Load() != 1 || !o.stopped {
		t.Errorf("scenes = %d, details = %d, listing = %d, stopped = %v; want 2, 2, 1, true",
			len(o.scenes), details.Load(), listing.Load(), o.stopped)
	}
}

func TestLateListingFailureKeepsCollectedScenes(t *testing.T) {
	o := runWalk(t, scraper.ListOpts{}, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = w.Write([]byte(detailPage))
		case r.URL.Query().Get("p") == "1":
			_, _ = w.Write([]byte(card("1", "Oct 1, 2019") + card("2", "Oct 2, 2019") + pager))
		default:
			w.WriteHeader(http.StatusInternalServerError)
		}
	})
	if len(o.scenes) != 2 || len(o.errs) != 1 || o.stopped {
		t.Errorf("scenes = %d, errors = %d, stopped = %v; want 2, 1, false", len(o.scenes), len(o.errs), o.stopped)
	}
}

func TestUnparseableDateIsReported(t *testing.T) {
	o := runWalk(t, scraper.ListOpts{}, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/video/") {
			_, _ = w.Write([]byte(`<h2 class="videoTitle">T</h2><div class="videoDate">Feb 31, 2019</div>`))
			return
		}
		_, _ = w.Write([]byte(card("1", "") + `<div class="pagination"><a href="/updates?p=1">1</a></div>`))
	})
	var parse int
	for _, e := range o.errs {
		if scraper.Classify(e) == scraper.FailureParse {
			parse++
		}
	}
	if len(o.scenes) != 1 || parse != 1 {
		t.Errorf("scenes = %d, parse errors = %d, want 1 and 1", len(o.scenes), parse)
	}
}

func TestEmptyCatalogueIsAParseError(t *testing.T) {
	o := runWalk(t, scraper.ListOpts{}, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`<html></html>`))
	})
	if len(o.errs) != 1 || scraper.Classify(o.errs[0]) != scraper.FailureParse {
		t.Errorf("errors = %v, want one parse error", o.errs)
	}
}
