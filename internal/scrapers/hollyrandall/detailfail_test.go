package hollyrandall

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// A scene whose own page fails has neither ID nor title: one error, no scene,
// and the other scene still arrives.
func TestDetailFailureIsReported(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "updates_1_p.html"):
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case strings.Contains(r.URL.Path, "built-for-speed"):
			_, _ = fmt.Fprint(w, detailHTML("8514", "Built for Speed", "Angela.", "AngelaWhite", "Angela White"))
		case strings.Contains(r.URL.Path, "festival-vibes"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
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
		}
	}
	if len(ids) != 1 || ids[0] != "8514" {
		t.Errorf("scenes = %v, want [8514]", ids)
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}
