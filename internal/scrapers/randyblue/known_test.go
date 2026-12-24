package randyblue

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// pagedServer serves two listing pages; slugs in broken get a 404 detail.
func pagedServer(t *testing.T, broken map[string]bool) *Scraper {
	t.Helper()
	ids := map[string]string{"A-One": "101", "A-Two": "102", "B-One": "201", "B-Two": "202"}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case strings.Contains(p, "videos_1_d.html"):
			_, _ = fmt.Fprint(w, `<a href="/scenes/A-One_vids.html">x</a><a href="/scenes/A-Two_vids.html">x</a>`)
		case strings.Contains(p, "videos_2_d.html"):
			_, _ = fmt.Fprint(w, `<a href="/scenes/B-One_vids.html">x</a><a href="/scenes/B-Two_vids.html">x</a>`)
		case strings.HasPrefix(p, "/scenes/"):
			slug := strings.TrimSuffix(strings.TrimPrefix(p, "/scenes/"), "_vids.html")
			if broken[slug] {
				http.NotFound(w, r)
				return
			}
			_, _ = fmt.Fprint(w, detailHTML(slug, ids[slug], "06/10/2026"))
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	t.Cleanup(ts.Close)
	orig := siteBase
	siteBase = ts.URL
	t.Cleanup(func() { siteBase = orig })
	return &Scraper{Client: ts.Client()}
}

// The stored ID (content ID) is only on the detail page, so a stored scene's
// detail cannot be skipped; this pins the round trip.
func TestKnownRoundTrip(t *testing.T) {
	s := pagedServer(t, nil)
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "studioURL", o)
	}
	if first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{}); len(first) != 4 {
		t.Fatalf("first run: %d scenes, want 4", len(first))
	}
}

func TestAllDetailsFailedPageDoesNotEndWalk(t *testing.T) {
	s := pagedServer(t, map[string]bool{"A-One": true, "A-Two": true})
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	errs := 0
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindError:
			errs++
		}
	}
	if len(ids) != 2 || ids[0] != "201" {
		t.Errorf("scenes = %v, want both page 2 scenes", ids)
	}
	if errs != 2 {
		t.Errorf("errors = %d, want 2", errs)
	}
}
