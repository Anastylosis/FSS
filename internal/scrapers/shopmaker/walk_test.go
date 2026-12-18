package shopmaker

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

func card(id, date string, video bool) string {
	meta := ""
	if date != "" {
		meta += `<span title="Published at"><span class="fa5-text">` + date + `</span></span>&minus;`
	}
	if video {
		meta += `<span title="Media"><span class="fa5-text">10:00 minutes</span></span></div>`
	} else {
		meta += `</div>`
	}
	return fmt.Sprintf(`<div class="card" id="collection_%[1]s"><div class="card-body"><div class="meta-description">%[2]s`+
		`<h2 class="card-title"><a href="/collections/s%[1]s">Scene %[1]s</a></h2></div></div>`, id, meta)
}

type results struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

func runWalk(t *testing.T, studioURL string, opts scraper.ListOpts, handler func(w http.ResponseWriter, r *http.Request)) (*results, int32) {
	t.Helper()
	var details atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/page/") && strings.HasPrefix(r.URL.Path, "/collections/") {
			details.Add(1)
		}
		handler(w, r)
	}))
	defer srv.Close()
	s := newFor("kinkymistresses")
	s.base = srv.URL
	opts.Workers = 1
	ch, err := s.ListScenes(context.Background(), studioURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	r := &results{}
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
	return r, details.Load()
}

func TestKnownSceneEndsWalkAfterItsPage(t *testing.T) {
	var listing atomic.Int32
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "kinkymistresses", ID: "2"}: true}}
	r, details := runWalk(t, "https://kinkymistresses.com/", opts, func(w http.ResponseWriter, req *http.Request) {
		if strings.Contains(req.URL.Path, "/page/") {
			listing.Add(1)
			_, _ = w.Write([]byte(card("1", "2026-01-01", true) + card("2", "2026-01-02", true) + card("3", "2026-01-03", true)))
			return
		}
		_, _ = w.Write([]byte(`<meta property="og:description" content="d">`))
	})
	if len(r.scenes) != 2 || r.scenes[0].Scene.ID == "2" || r.scenes[1].Scene.ID == "2" {
		t.Errorf("scenes = %+v, want 1 and 3 (2 is known, 3 follows it on the page)", r.scenes)
	}
	if details != 2 {
		t.Errorf("detail requests = %d, want 2", details)
	}
	if listing.Load() != 1 || !r.stopped {
		t.Errorf("listing requests = %d, stopped = %v, want 1 and true", listing.Load(), r.stopped)
	}
}

func TestLateListingFailureKeepsCollectedScenes(t *testing.T) {
	r, _ := runWalk(t, "https://kinkymistresses.com/", scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request) {
		switch {
		case strings.HasSuffix(req.URL.Path, "/page/1"):
			_, _ = w.Write([]byte(card("1", "2026-01-01", true) + card("2", "2026-01-02", true)))
		case strings.Contains(req.URL.Path, "/page/"):
			w.WriteHeader(http.StatusInternalServerError)
		default:
			_, _ = w.Write([]byte(`<meta property="og:description" content="d">`))
		}
	})
	if len(r.scenes) != 2 || len(r.errs) != 1 || r.stopped {
		t.Errorf("scenes = %d, errors = %d, stopped = %v, want 2, 1, false", len(r.scenes), len(r.errs), r.stopped)
	}
}

func TestUnparseableDateIsReported(t *testing.T) {
	r, _ := runWalk(t, "https://kinkymistresses.com/", scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/page/1") {
			_, _ = w.Write([]byte(card("1", "16/08/2026", true)))
			return
		}
		if strings.Contains(req.URL.Path, "/page/") {
			return
		}
		_, _ = w.Write([]byte(`<meta property="og:description" content="d">`))
	})
	if len(r.scenes) != 1 || len(r.errs) != 1 || scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("scenes = %d, errors = %v, want the scene plus one parse error", len(r.scenes), r.errs)
	}
}

func TestPageOfPhotoSetsDoesNotEndModelWalk(t *testing.T) {
	r, _ := runWalk(t, "https://kinkymistresses.com/models/x", scraper.ListOpts{}, func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/models/x":
			_, _ = w.Write([]byte(card("1", "2026-01-01", false)))
		case req.URL.Path == "/models/x/page/2":
			_, _ = w.Write([]byte(card("2", "2026-01-02", true)))
		case strings.Contains(req.URL.Path, "/page/"):
		default:
			_, _ = w.Write([]byte(`<meta property="og:description" content="d">`))
		}
	})
	if len(r.scenes) != 1 || r.scenes[0].Scene.ID != "2" {
		t.Errorf("scenes = %+v, want scene 2 from behind the photo-only page", r.scenes)
	}
}

func TestEmptyCatalogueIsAParseErrorButEmptyModelIsNot(t *testing.T) {
	empty := func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`<html></html>`)) }
	r, _ := runWalk(t, "https://kinkymistresses.com/", scraper.ListOpts{}, empty)
	if len(r.errs) != 1 || scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("catalogue errors = %v, want one parse error", r.errs)
	}
	r, _ = runWalk(t, "https://kinkymistresses.com/models/x", scraper.ListOpts{}, empty)
	if len(r.errs) != 0 {
		t.Errorf("model errors = %v, want none", r.errs)
	}
}
