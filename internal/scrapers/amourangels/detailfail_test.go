package amourangels

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A set whose own page fails has no title to keep it by: one error, no scene,
// and the other set still arrives.
func TestDetailFailureIsReported(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos2.html":
			_, _ = fmt.Fprint(w, listingHTML("100", "101"))
		case strings.HasPrefix(r.URL.Path, "/z_cover_100"):
			_, _ = fmt.Fprint(w, detailHTML("First Set", "BY ALEX", "2026-01-02", "10:30"))
		default:
			w.WriteHeader(http.StatusNotFound)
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
	errs := 0
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			ids = append(ids, r.Scene.ID)
			if r.Scene.DetailMissing {
				t.Errorf("scene %s marked DetailMissing", r.Scene.ID)
			}
		}
	}
	if len(ids) != 1 || ids[0] != "100" {
		t.Errorf("scenes = %v, want [100]", ids)
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}
