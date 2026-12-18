package materiall

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A date that will not parse is reported beside a complete scene; the detail
// page was read, so the scene is not marked DetailMissing.
func TestBadDateKeepsACompleteScene(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/works/"):
			_, _ = w.Write([]byte("<html><body></body></html>"))
		case strings.Contains(r.URL.RawQuery, "wp/v2/tags"):
			_, _ = w.Write([]byte(`[]`))
		case strings.Contains(r.URL.RawQuery, "wp/v2/works"):
			_, _ = w.Write([]byte(`[{"id":1,"date_gmt":"soon","slug":"a-1","link":"` + srv.URL + `/works/a-1/","title":{"rendered":"A"},"tags":[]}]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	s := &Scraper{Client: srv.Client()}
	ch, _ := s.ListScenes(context.Background(), "https://materiall.jp/", scraper.ListOpts{})
	var scenes, parseErrs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing || r.Err != nil || r.Scene.Title == "" {
				t.Errorf("scene = %+v, err %v; want complete and unmarked", r.Scene, r.Err)
			}
		case scraper.KindError:
			if scraper.Classify(r.Err) == scraper.FailureParse {
				parseErrs++
			} else {
				t.Errorf("error %v", r.Err)
			}
		}
	}
	if scenes != 1 || parseErrs != 1 {
		t.Errorf("scenes=%d parse errors=%d, want 1 and 1", scenes, parseErrs)
	}
}
