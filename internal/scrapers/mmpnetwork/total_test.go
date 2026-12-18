package mmpnetwork

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestListingSendsPagerTotal(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/updates":
			_, _ = w.Write(serveFixture(t, "listing_page1.html", srv.URL))
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = w.Write(serveFixture(t, "detail.html", srv.URL))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	s := newFor("povbitch")
	s.base = srv.URL
	ch, err := s.ListScenes(context.Background(), "https://povbitch.com/", scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	var totals []int
	for r := range ch {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// The fixture's pager ends at page 24 and page 1 holds 2 cards.
	if len(totals) != 1 || totals[0] != 48 {
		t.Errorf("totals = %v, want [48]", totals)
	}
}
