package randyblue

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestDetailPageFailureIsReportedAndSceneDropped(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "videos_1_d.html"):
			_, _ = fmt.Fprint(w, listingHTML())
		case strings.Contains(r.URL.Path, "Alex-Kof"):
			_, _ = fmt.Fprint(w, detailHTML("Alex Kof & Serg Shepard", "15509", "06/10/2026"))
		case strings.Contains(r.URL.Path, "Beau-Butler"):
			http.NotFound(w, r)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer ts.Close()
	siteBase = ts.URL

	s := &Scraper{Client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(ids) != 1 || ids[0] != "15509" {
		t.Errorf("scenes = %v, want only 15509", ids)
	}
	if len(errs) != 1 {
		t.Errorf("errors = %v, want exactly one for the Beau-Butler page", errs)
	}
}
