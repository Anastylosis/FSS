package mysatin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

type walkOut struct {
	scenes  []scraper.SceneResult
	errs    []error
	stopped bool
}

// runWith serves the package fixtures, except that a path in fail answers 500
// and one in override answers with the given body.
func runWith(t *testing.T, studioURL string, opts scraper.ListOpts, fail map[string]bool, override map[string]string) *walkOut {
	t.Helper()
	pages := map[string]string{
		"/updates":          "updates.html",
		"/updates2.html":    "updates2.html",
		"/models":           "models.html",
		"/models/Bex-White": "model.html",
		"/models/Bad-Dolly": "model.html",
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail[r.URL.Path] {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if body, ok := override[r.URL.Path]; ok {
			_, _ = w.Write([]byte(body))
			return
		}
		name := pages[r.URL.Path]
		if strings.HasPrefix(r.URL.Path, "/free-satin-gallery/") {
			name = "detail.html"
		}
		if name == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(readFixture(t, name))
	}))
	defer srv.Close()

	s := New(sites[0])
	s.base = srv.URL
	s.client = srv.Client()
	opts.Workers = 1
	ch, err := s.ListScenes(context.Background(), studioURL, opts)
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

func TestLateListingFailureKeepsCollectedSets(t *testing.T) {
	base := runWith(t, "https://www.mysatin.com/", scraper.ListOpts{}, nil, nil)
	if len(base.scenes) == 0 || len(base.errs) != 0 {
		t.Fatalf("baseline: %d scenes, %v", len(base.scenes), base.errs)
	}

	got := runWith(t, "https://www.mysatin.com/", scraper.ListOpts{}, map[string]bool{"/updates2.html": true}, nil)
	if len(got.errs) != 1 || len(got.scenes) != 2 {
		t.Errorf("updates page 2 down: %d scenes, errors %v, want the 2 sets of page 1 and one error", len(got.scenes), got.errs)
	}

	got = runWith(t, "https://www.mysatin.com/", scraper.ListOpts{}, map[string]bool{"/models": true}, nil)
	if len(got.errs) != 1 || len(got.scenes) != 3 {
		t.Errorf("models index down: %d scenes, errors %v, want the updates pages' sets and one error", len(got.scenes), got.errs)
	}
}

func TestFailedDetailKeepsTheSetMarked(t *testing.T) {
	got := runWith(t, "https://www.mysatin.com/models/Bex-White", scraper.ListOpts{}, map[string]bool{"/free-satin-gallery/bexredrobe.html": true}, nil)
	var bad *scraper.SceneResult
	for i, r := range got.scenes {
		if r.Scene.ID == "bexredrobe" {
			bad = &got.scenes[i]
		}
	}
	if bad == nil {
		t.Fatalf("set bexredrobe dropped; scenes = %d, errors = %v", len(got.scenes), got.errs)
	}
	if bad.Err == nil || !bad.Scene.DetailMissing || bad.Scene.Title == "" {
		t.Errorf("scene = %+v err = %v, want a marked scene with its listing title", bad.Scene, bad.Err)
	}
}

func TestKnownSetIsAskedUnderTheSceneSiteID(t *testing.T) {
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "mysatin", ID: "bexwhitepinknightie2"}: true}}
	got := runWith(t, "https://www.mysatin.com/", opts, nil, nil)
	if !got.stopped {
		t.Error("no StoppedEarly: the known set was not matched under SiteID mysatin")
	}
}

func TestUnparseableDateIsReported(t *testing.T) {
	got := runWith(t, "https://www.mysatin.com/models/Bex-White", scraper.ListOpts{}, nil, map[string]string{
		"/models/Bex-White": strings.Replace(string(readFixture(t, "model.html")), `class="setdate">2019-03-01`, `class="setdate">2019-13-45`, 1),
	})
	var parse int
	for _, e := range got.errs {
		if scraper.Classify(e) == scraper.FailureParse {
			parse++
		}
	}
	if parse == 0 || len(got.scenes) != 2 {
		t.Errorf("scenes = %d, parse errors = %d, want 2 scenes and one parse error", len(got.scenes), parse)
	}
}
