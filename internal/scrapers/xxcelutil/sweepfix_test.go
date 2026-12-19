package xxcelutil

import (
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownScenesRoundTrip(t *testing.T) {
	ts := newWalkServer(t, []string{card("a") + card("b")}, false, nil)
	first, errs, _ := walk(t, ts, scraper.ListOpts{})
	if len(first) != 2 || len(errs) != 0 {
		t.Fatalf("first run: %d scenes, errs %v", len(first), errs)
	}
	known := map[scraper.SceneKey]bool{}
	for _, r := range first {
		known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
	}
	before := len(ts.paths())
	again, errs, stopped := walk(t, ts, scraper.ListOpts{KnownScenes: known})
	if len(again) != 0 || len(errs) != 0 || !stopped {
		t.Errorf("second run: scenes=%d errs=%v stopped=%v", len(again), errs, stopped)
	}
	var details atomic.Int32
	for _, p := range ts.paths()[before:] {
		if !strings.HasPrefix(p, "/movies/page-") {
			details.Add(1)
		}
	}
	if details.Load() != 0 {
		t.Errorf("detail requests = %d, want 0", details.Load())
	}
}

func TestChangedMarkupIsAParseError(t *testing.T) {
	ts := newWalkServer(t, []string{`<html>redesigned</html>`}, false, nil)
	scenes, errs, _ := walk(t, ts, scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes=%d errs=%v, want one parse error", len(scenes), errs)
	}
}
