package tokyohot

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

func pagedServer(t *testing.T, pages map[string][]string, broken map[string]bool, details *atomic.Int32) {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/product/" {
			var b strings.Builder
			for _, c := range pages[r.URL.Query().Get("page")] {
				fmt.Fprintf(&b, `<a href="/product/%s/"><img src="x"></a>`, c)
			}
			_, _ = fmt.Fprint(w, "<html><body>"+b.String()+"</body></html>")
			return
		}
		details.Add(1)
		code := strings.Trim(strings.TrimPrefix(r.URL.Path, "/product/"), "/")
		if broken[code] {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, detailHTML)
	}))
	t.Cleanup(ts.Close)
	orig := siteBase
	siteBase = ts.URL
	t.Cleanup(func() { siteBase = orig })
}

func TestKnownScenesSkipDetailRequests(t *testing.T) {
	var details atomic.Int32
	broken := map[string]bool{}
	pagedServer(t, map[string][]string{"1": {"a1", "a2"}, "2": {"b1", "b2"}}, broken, &details)
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		details.Store(0)
		return New().ListScenes(context.Background(), "https://www.tokyo-hot.com", o)
	}
	if first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{}); len(first) != 4 {
		t.Fatalf("first run: %d scenes, want 4", len(first))
	}

	broken["a1"] = true // its detail would 404
	details.Store(0)
	ch, err := New().ListScenes(context.Background(), "https://www.tokyo-hot.com",
		scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "tokyohot", ID: "a1"}: true}})
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindError:
			t.Errorf("error for a stored scene: %v", r.Err)
		case scraper.KindScene:
			if r.Scene.ID == "a1" || r.Scene.DetailMissing {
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
	broken := map[string]bool{"a1": true, "a2": true}
	pagedServer(t, map[string][]string{"1": {"a1", "a2"}, "2": {"b1", "b2"}}, broken, &details)
	ch, err := New().ListScenes(context.Background(), "https://www.tokyo-hot.com", scraper.ListOpts{})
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
	if len(ids) != 2 || ids[0] != "b1" {
		t.Errorf("scenes = %v, want both page 2 scenes", ids)
	}
	if errs != 2 {
		t.Errorf("errors = %d, want 2", errs)
	}
}
