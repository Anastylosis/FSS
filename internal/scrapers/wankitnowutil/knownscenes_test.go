package wankitnowutil

import (
	"context"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// With only KnownScenes set, a rerun of each mode sends nothing and says it
// stopped early.
func TestKnownScenesAloneStopTheRerun(t *testing.T) {
	scenes := []sceneJSON{
		{ID: 1, Title: "One", Slug: "one"},
		{ID: 2, Title: "Two", Slug: "two"},
	}
	srv := newTestServerWithModels(scenes, 1, map[string][]sceneJSON{"jane-doe": scenes})
	defer srv.Close()
	cfg := testCfg
	cfg.BaseURL = srv.URL
	s := New(cfg)

	for _, url := range []string{srv.URL + "/", srv.URL + "/models/jane-doe"} {
		ch, _ := s.ListScenes(context.Background(), url, scraper.ListOpts{})
		first := testutil.CollectScenes(t, ch)
		if len(first) != 2 {
			t.Fatalf("%s first run: %d scenes", url, len(first))
		}
		known := map[scraper.SceneKey]bool{}
		for _, sc := range first {
			known[scraper.SceneKey{SiteID: sc.SiteID, ID: sc.ID}] = true
		}
		ch, _ = s.ListScenes(context.Background(), url, scraper.ListOpts{KnownScenes: known})
		got, stopped := testutil.CollectScenesWithStop(t, ch)
		if len(got) != 0 || !stopped {
			t.Errorf("%s rerun: scenes %d, stopped %v", url, len(got), stopped)
		}
	}
}
