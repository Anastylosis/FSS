package caribbeancom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func pagedListing(ids ...string) string {
	var b strings.Builder
	b.WriteString("<html><body>")
	for _, id := range ids {
		fmt.Fprintf(&b, `<div class="media"><a href="/moviepages/%s/index.html"><img class="media-image" itemprop="thumbnail" src="https://img/%s.jpg" alt="x"></a></div>`, id, id)
	}
	return b.String() + "</body></html>"
}

// pagedServer serves pages of cards; detail requests for ids in broken return 404.
func pagedServer(t *testing.T, pages map[string][]string, broken map[string]bool, details *atomic.Int32) *httptest.Server {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		if strings.HasPrefix(p, "/moviepages/") {
			details.Add(1)
			id := strings.Split(p, "/")[2]
			if broken[id] {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(eucjp(t, detailHTML()))
			return
		}
		_, _ = w.Write(eucjp(t, pagedListing(pages[p]...)))
	}))
	t.Cleanup(ts.Close)
	orig := siteBase
	siteBase = ts.URL
	t.Cleanup(func() { siteBase = orig })
	return ts
}

func TestKnownScenesSkipDetailRequests(t *testing.T) {
	var details atomic.Int32
	pages := map[string][]string{
		"/listpages/all1.htm": {"010101-001", "010101-002"},
		"/listpages/all2.htm": {"020202-001", "020202-002"},
	}
	broken := map[string]bool{}
	ts := pagedServer(t, pages, broken, &details)
	s := &Scraper{Client: ts.Client()}
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		details.Store(0)
		return s.ListScenes(context.Background(), "studioURL", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 4 {
		t.Fatalf("first run: %d scenes, want 4", len(first))
	}

	known := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: siteID, ID: "010101-001"}: true}}
	broken["010101-001"] = true // its detail would 404
	details.Store(0)
	ch, err := s.ListScenes(context.Background(), "studioURL", known)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindError:
			t.Errorf("error for a stored scene: %v", r.Err)
		case scraper.KindScene:
			if r.Scene.ID == "010101-001" || r.Scene.DetailMissing {
				t.Errorf("unexpected scene %+v", r.Scene)
			}
		}
	}
	if n := details.Load(); n != 1 {
		t.Errorf("detail requests = %d, want 1 (only the unstored card)", n)
	}
}

func TestAllDetailsFailedPageDoesNotEndWalk(t *testing.T) {
	var details atomic.Int32
	pages := map[string][]string{
		"/listpages/all1.htm": {"010101-001", "010101-002"},
		"/listpages/all2.htm": {"020202-001", "020202-002"},
	}
	broken := map[string]bool{"010101-001": true, "010101-002": true}
	ts := pagedServer(t, pages, broken, &details)
	s := &Scraper{Client: ts.Client()}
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
	if len(ids) != 2 || ids[0] != "020202-001" {
		t.Errorf("scenes = %v, want both page 2 scenes", ids)
	}
	if errs != 2 {
		t.Errorf("errors = %d, want 2", errs)
	}
}
