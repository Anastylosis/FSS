package czechavutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func TestFilteredURLRequestsADifferentFirstPage(t *testing.T) {
	cases := []struct {
		name, path, wantFirst string
		wantScenes            int
	}{
		{"main listing", "", "/sitemap.xml", 2},
		{"performer search", "/pages/search/?q=Tereza&adult-performer", "/pages/search/", 2},
		{"single scene", "/video/scene-1/", "/video/scene-1/", 1},
		{"single scene without slash", "/video/scene-2", "/video/scene-2/", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			first := ""
			var ts *httptest.Server
			ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if first == "" {
					first = r.URL.Path
				}
				mu.Unlock()
				switch {
				case r.URL.Path == "/sitemap.xml":
					_, _ = fmt.Fprint(w, buildSitemap(ts.Listener.Addr().String(), []int{1, 2}))
				case r.URL.Path == "/pages/search/":
					_, _ = fmt.Fprint(w, `<a href="/video/scene-1/">1</a><a href="/video/scene-2/">2</a>`)
				case strings.HasPrefix(r.URL.Path, "/video/scene-"):
					var id int
					_, _ = fmt.Sscanf(r.URL.Path, "/video/scene-%d/", &id)
					_, _ = fmt.Fprintf(w, searchDetailTpl, id, id, id)
				default:
					http.NotFound(w, r)
				}
			}))
			defer ts.Close()
			s := &Scraper{
				cfg:    SiteConfig{SiteID: "test", Domain: ts.Listener.Addr().String(), Studio: "Test"},
				Client: ts.Client(),
				Base:   ts.URL,
			}
			ch, err := s.ListScenes(context.Background(), ts.URL+c.path, scraper.ListOpts{})
			if err != nil {
				t.Fatal(err)
			}
			got := testutil.CollectScenes(t, ch)
			mu.Lock()
			defer mu.Unlock()
			if first != c.wantFirst {
				t.Errorf("first request = %q, want %q", first, c.wantFirst)
			}
			if len(got) != c.wantScenes {
				t.Errorf("scenes = %d, want %d", len(got), c.wantScenes)
			}
			for _, sc := range got {
				if sc.StudioURL != ts.URL+c.path {
					t.Errorf("StudioURL = %q", sc.StudioURL)
				}
			}
		})
	}
}
