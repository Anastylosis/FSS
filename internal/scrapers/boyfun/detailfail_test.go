package boyfun

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A scene whose own page fails keeps its listing data, marked DetailMissing,
// with one error; the other scene arrives complete.
func TestDetailFailureIsReported(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "beach-fun-15940"):
			w.WriteHeader(http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = fmt.Fprint(w, detailHTML())
		default:
			_, _ = fmt.Fprint(w, listingHTML(siteBase))
		}
	}))
	defer ts.Close()
	siteBase = ts.URL

	s := &Scraper{Client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), "studioURL", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	missing := map[string]bool{}
	errs := 0
	for r := range ch {
		if r.Err != nil {
			errs++
		}
		if r.Kind == scraper.KindScene {
			missing[r.Scene.ID] = r.Scene.DetailMissing
		}
	}
	if len(missing) != 2 || missing["15957"] || !missing["15940"] {
		t.Errorf("DetailMissing by scene = %v, want only 15940 marked", missing)
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}
