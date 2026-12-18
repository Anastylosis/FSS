package ladyfyre

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func collect(ch <-chan scraper.SceneResult) (scenes []scraper.SceneResult, errs []error, stopped bool) {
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

func listingServer(detail func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d"):
			_, _ = w.Write([]byte(strings.ReplaceAll(listingHTML, "https://www.ladyfyre.com", "")))
		case strings.Contains(r.URL.Path, "/updates/"):
			detail(w, r)
		default:
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
}

// The first card is known: the card behind it is still sent, and the known
// one costs no detail request.
func TestKnownFirstCardDoesNotHideTheRestOfThePage(t *testing.T) {
	var knownFetched atomic.Bool
	ts := listingServer(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "Ridding-Yourself") {
			knownFetched.Store(true)
		}
		_, _ = w.Write([]byte(detailHTML))
	})
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{
		Workers:     1,
		KnownIDs:    map[string]bool{"Ridding-Yourself-of-Masculine-Mannerisms": true},
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "ladyfyre", ID: "Ridding-Yourself-of-Masculine-Mannerisms"}: true},
	})
	scenes, errs, stopped := collect(ch)
	if len(errs) != 0 || len(scenes) != 1 || scenes[0].Scene.ID != "Therapist-Part-3" || !stopped {
		t.Errorf("scenes=%d errs=%v stopped=%v", len(scenes), errs, stopped)
	}
	if knownFetched.Load() {
		t.Error("detail requested for a known scene")
	}
}

func TestFailedDetailKeepsTheScene(t *testing.T) {
	ts := listingServer(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "Therapist-Part-3") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(detailHTML))
	})
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(ch)
	if len(errs) != 0 || len(scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v, want 2 scenes and no separate error", len(scenes), errs)
	}
	for _, r := range scenes {
		failed := r.Scene.ID == "Therapist-Part-3"
		if r.Scene.DetailMissing != failed || (r.Err != nil) != failed {
			t.Errorf("%s: DetailMissing=%v err=%v", r.Scene.ID, r.Scene.DetailMissing, r.Err)
		}
		if failed && (r.Scene.Title == "" || r.Scene.URL == "") {
			t.Errorf("failed scene lost its listing fields: %+v", r.Scene)
		}
	}
}

func TestEmptyFirstListingPageIsAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("<html>redesign</html>"))
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Workers: 1})
	_, errs, _ := collect(ch)
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}

func TestUnreadableDateIsReported(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d"):
			_, _ = w.Write([]byte(strings.ReplaceAll(strings.ReplaceAll(listingHTML, "https://www.ladyfyre.com", ""), "05/16/2026", "13/45/2026")))
		case strings.Contains(r.URL.Path, "/updates/"):
			_, _ = w.Write([]byte(detailHTML))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}

	ch, _ := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Workers: 1})
	scenes, errs, _ := collect(ch)
	if len(scenes) != 2 || len(errs) != 1 {
		t.Fatalf("scenes=%d errs=%v, want both scenes and one parse error for the bad date", len(scenes), errs)
	}
	for _, e := range errs {
		if scraper.Classify(e) != scraper.FailureParse {
			t.Errorf("error %v is not a parse error", e)
		}
	}
}
