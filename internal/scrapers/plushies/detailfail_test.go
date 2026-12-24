package plushies

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestDetailPageFailureIsReportedAndMarked(t *testing.T) {
	listing, detail := read(t, "listing.html"), read(t, "detail.html")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/tour/categories/movies.html" || r.URL.Path == "/tour/categories/movies_2.html":
			_, _ = w.Write(bytes.ReplaceAll(listing, []byte("https://plushies.tv"), []byte(srv.URL)))
		case strings.Contains(r.URL.Path, "Only-Body-Language"):
			http.NotFound(w, r)
		default:
			_, _ = w.Write(detail)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	s := New()
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://plushies.tv", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var marked, complete, separate int
	for r := range ch {
		switch {
		case r.Kind == scraper.KindError:
			separate++
		case r.Kind == scraper.KindScene && r.Scene.DetailMissing && r.Err != nil:
			marked++
		case r.Kind == scraper.KindScene && r.Err == nil && !r.Scene.DetailMissing:
			complete++
		}
	}
	if marked != 1 || complete != 1 || separate != 0 {
		t.Errorf("marked scenes = %d, complete scenes = %d, separate errors = %d; want 1, 1, 0", marked, complete, separate)
	}
}

func TestUntitledCardWithFailedDetailIsOnlyAnError(t *testing.T) {
	listing := bytes.Replace(read(t, "listing.html"), []byte(">Getting Ready For Tinder Date</a>"), []byte("></a>"), 1)
	detail := read(t, "detail.html")
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/tour/categories/movies.html" || r.URL.Path == "/tour/categories/movies_2.html":
			_, _ = w.Write(bytes.ReplaceAll(listing, []byte("https://plushies.tv"), []byte(srv.URL)))
		case strings.Contains(r.URL.Path, "Getting-Ready-For-Tinder-Date"):
			http.NotFound(w, r)
		default:
			_, _ = w.Write(detail)
		}
	}))
	defer srv.Close()
	old := siteBase
	siteBase = srv.URL
	defer func() { siteBase = old }()

	s := New()
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), "https://plushies.tv", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var errs, scenes int
	for r := range ch {
		switch r.Kind {
		case scraper.KindError:
			errs++
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing || r.Scene.Title == "" {
				t.Errorf("scene %s: marked or untitled", r.Scene.ID)
			}
		}
	}
	if errs != 1 || scenes != 1 {
		t.Errorf("errors = %d, scenes = %d; want 1, 1", errs, scenes)
	}
}
