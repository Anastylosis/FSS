package baltan

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func TestDetailFailureIsReportedAndMarked(t *testing.T) {
	listing, detail := read(t, "listing.html"), read(t, "detail.html")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/items/search":
			_, _ = w.Write(listing)
		case "/items/detail/TEST002":
			w.WriteHeader(http.StatusNotFound)
		case "/items/detail/TEST001":
			_, _ = w.Write(detail)
		default:
			_, _ = w.Write(listing)
		}
	}))
	defer srv.Close()
	baseOverride = srv.URL
	defer func() { baseOverride = "" }()

	s := newScraper(sites[0])
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://baltan-av.com/items/search", scraper.ListOpts{})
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
		if want := sc.ID == "TEST002"; sc.DetailMissing != want {
			t.Errorf("scene %s DetailMissing = %v, want %v", sc.ID, sc.DetailMissing, want)
		}
	}
}
