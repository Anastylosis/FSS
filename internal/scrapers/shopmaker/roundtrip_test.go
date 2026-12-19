package shopmaker

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestKnownScenesOnlyRoundTrip(t *testing.T) {
	handler := func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.URL.Path == "/models/x", strings.HasSuffix(req.URL.Path, "/page/1"):
			_, _ = w.Write([]byte(card("1", "2026-01-01", true) + card("2", "2026-01-02", true)))
		case strings.Contains(req.URL.Path, "/page/"):
		default:
			_, _ = w.Write([]byte(`<meta property="og:description" content="d">`))
		}
	}
	for _, studio := range []string{
		"https://kinkymistresses.com/",
		"https://kinkymistresses.com/models/x",
		"https://kinkymistresses.com/collections?category=c",
	} {
		first, _ := runWalk(t, studio, scraper.ListOpts{}, handler)
		known := map[scraper.SceneKey]bool{}
		for _, r := range first.scenes {
			known[scraper.SceneKey{SiteID: r.Scene.SiteID, ID: r.Scene.ID}] = true
		}
		if len(known) != 2 || len(first.errs) != 0 {
			t.Fatalf("%s: first run %d scenes, errs %v", studio, len(known), first.errs)
		}
		again, details := runWalk(t, studio, scraper.ListOpts{KnownScenes: known}, handler)
		if len(again.scenes) != 0 || !again.stopped || details != 0 || len(again.errs) != 0 {
			t.Errorf("%s: scenes=%d stopped=%v details=%d errs=%v", studio, len(again.scenes), again.stopped, details, again.errs)
		}
	}
}
