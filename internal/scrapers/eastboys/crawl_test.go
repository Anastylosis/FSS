package eastboys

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

type run struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped int
}

func scrape(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) run {
	t.Helper()
	s := New()
	s.client = ts.Client()
	s.base = ts.URL
	ch, err := s.ListScenes(context.Background(), s.base, opts)
	if err != nil {
		t.Fatal(err)
	}
	var r run
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			r.scenes = append(r.scenes, res)
		case scraper.KindError:
			r.errs = append(r.errs, res.Err)
		case scraper.KindStoppedEarly:
			r.stopped++
		}
	}
	return r
}

func serve(listing string, failDetail bool, hits *[]string) *httptest.Server {
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("/tour/video", func(w http.ResponseWriter, r *http.Request) {
		if p := r.URL.Query().Get("page"); p == "" || p == "1" {
			_, _ = fmt.Fprint(w, listingPage(listing))
			return
		}
		_, _ = fmt.Fprint(w, listingPage(""))
	})
	mux.HandleFunc("/tour/eastboys-trailer/", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		*hits = append(*hits, r.URL.Path)
		mu.Unlock()
		if failDetail {
			http.Error(w, "gone", http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprint(w, "<html></html>")
	})
	return httptest.NewServer(mux)
}

func TestFailedDetailKeepsOneMarkedScene(t *testing.T) {
	var hits []string
	ts := serve(card1+card2, true, &hits)
	defer ts.Close()
	r := scrape(t, ts, scraper.ListOpts{})
	if len(r.scenes) != 2 || len(r.errs) != 0 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes carrying their errors", len(r.scenes), r.errs)
	}
	for _, res := range r.scenes {
		if !res.Scene.DetailMissing || res.Err == nil || res.Scene.Title == "" {
			t.Errorf("scene %s: missing=%v err=%v", res.Scene.ID, res.Scene.DetailMissing, res.Err)
		}
	}
}

func TestKnownSceneSkippedBeforeDetail(t *testing.T) {
	var hits []string
	ts := serve(card1+card2, false, &hits)
	defer ts.Close()
	r := scrape(t, ts, scraper.ListOpts{KnownIDs: map[string]bool{"3730": true}})
	if len(r.scenes) != 1 || r.scenes[0].Scene.ID != "3729" || r.stopped != 1 {
		t.Errorf("scenes=%d stopped=%d, want the unknown scene and StoppedEarly", len(r.scenes), r.stopped)
	}
	for _, h := range hits {
		if strings.Contains(h, "/3730/") {
			t.Errorf("detail fetched for known scene: %s", h)
		}
	}
}

func TestUnparsableDateIsReported(t *testing.T) {
	var hits []string
	bad := strings.Replace(card1, "22-06-2026", "99-99-9999", 1)
	ts := serve(bad, false, &hits)
	defer ts.Close()
	r := scrape(t, ts, scraper.ListOpts{})
	if len(r.scenes) != 1 || len(r.errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want the scene kept and one error", len(r.scenes), r.errs)
	}
	if scraper.Classify(r.errs[0]) != scraper.FailureParse {
		t.Errorf("error kind = %v, want parse", scraper.Classify(r.errs[0]))
	}
}

func TestEmptyFirstPageIsParseError(t *testing.T) {
	var hits []string
	ts := serve("", false, &hits)
	defer ts.Close()
	r := scrape(t, ts, scraper.ListOpts{})
	if len(r.errs) != 1 {
		t.Errorf("errs = %v, want one parse error", r.errs)
	}
}
