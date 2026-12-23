package spunkworthy

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestDetailFailureIsReportedAndMarked(t *testing.T) {
	orig := siteBase
	defer func() { siteBase = orig }()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/preview/view_video/50343":
			w.WriteHeader(http.StatusNotFound)
		case strings.HasPrefix(r.URL.Path, "/preview/view_video/"):
			_, _ = fmt.Fprint(w, detailHTML())
		case r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, listingHTML())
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
	var scenes []models.Scene
	var errs []error
	for r := range ch {
		if r.Err != nil {
			errs = append(errs, r.Err)
		}
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r.Scene)
		}
	}
	if len(scenes) != 2 || len(errs) != 1 {
		t.Fatalf("scenes = %d, errors = %v; want 2 and 1", len(scenes), errs)
	}
	for _, sc := range scenes {
		if want := sc.ID == "50343"; sc.DetailMissing != want {
			t.Errorf("scene %s DetailMissing = %v, want %v", sc.ID, sc.DetailMissing, want)
		}
	}
}
