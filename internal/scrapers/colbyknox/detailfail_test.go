package colbyknox

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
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
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, listingJSON())
		case r.URL.Path == "/videos":
			_, _ = fmt.Fprint(w, `{"html":""}`)
		case r.URL.Path == "/video/be-right-back":
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprint(w, detailHTML())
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
	if len(missing) != 2 || missing["pup-poundtown"] || !missing["be-right-back"] {
		t.Errorf("DetailMissing by scene = %v, want only be-right-back marked", missing)
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}
