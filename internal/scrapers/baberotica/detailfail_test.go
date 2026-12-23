package baberotica

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestSitemapIndexFailureIsReportedAndFallbackStillRuns(t *testing.T) {
	page := fixturePage(t)
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/wp-sitemap-posts-vms_videos-1.xml":
			_, _ = fmt.Fprintf(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>%s/lucia-01/</loc></url></urlset>`, srv.URL)
		case "/lucia-01/":
			_, _ = fmt.Fprint(w, page)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := New()
	s.base = srv.URL
	ch, err := s.ListScenes(context.Background(), "https://baberoticavr.com", scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 1 || errs != 1 {
		t.Errorf("scenes = %d, errors = %d; want 1, 1", scenes, errs)
	}
}
