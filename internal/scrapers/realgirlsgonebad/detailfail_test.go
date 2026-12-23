package realgirlsgonebad

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// The scene's ID only exists on its detail page, so a failed page leaves
// nothing to keep: the error is the whole report.
func TestDetailFailureIsReported(t *testing.T) {
	orig := baseURL
	defer func() { baseURL = orig }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "videos_1_d.html"):
			_, _ = fmt.Fprint(w, listingHTML())
		case strings.Contains(r.URL.Path, "party-frolics-105"):
			_, _ = fmt.Fprint(w, detailHTML("8492", "Party Frolics 105", "4 April, 2026"))
		case strings.Contains(r.URL.Path, "public-nudity-2-part-4"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer ts.Close()
	baseURL = ts.URL

	s := &Scraper{Client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	var errs []error
	for r := range ch {
		if r.Err != nil {
			errs = append(errs, r.Err)
		}
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
			if r.Scene.DetailMissing {
				t.Errorf("scene %s marked DetailMissing", r.Scene.ID)
			}
		}
	}
	if len(ids) != 1 || ids[0] != "8492" || len(errs) != 1 {
		t.Fatalf("scenes = %v, errors = %v; want [8492] and 1 error", ids, errs)
	}
}
