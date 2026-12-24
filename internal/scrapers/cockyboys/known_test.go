package cockyboys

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

// The scene ID is the thumbnail's content id, which only the detail page
// carries, so a stored scene's detail request cannot be saved; Paginate drops
// the scene after the fetch.
func TestKnownScenesRoundTrip(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/scenes/the-first-scene"):
			_, _ = fmt.Fprint(w, detailHTML("4521", "The First Scene", "03/14/2024"))
		case strings.HasPrefix(r.URL.Path, "/scenes/second-scene"):
			_, _ = fmt.Fprint(w, detailHTML("4522", "Second & Best", "04/01/2024"))
		default:
			_, _ = fmt.Fprint(w, listingHTML())
		}
	}))
	defer ts.Close()
	siteBase = ts.URL

	s := &Scraper{Client: ts.Client()}
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "studioURL", o)
	}
	if first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{}); len(first) != 2 {
		t.Fatalf("first run emitted %d scenes, want 2", len(first))
	}
}
