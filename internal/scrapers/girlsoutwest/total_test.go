package girlsoutwest

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestListingSendsPagerTotal(t *testing.T) {
	page1 := `<html><body>` +
		makeSceneEntry("Scene-One", "One", "Ava", "10:00", "Jan 1, 2026", "7.50", "/t.jpg") +
		makeSceneEntry("Scene-Two", "Two", "Bella", "20:00", "Jan 2, 2026", "8.00", "/t.jpg") +
		`<div class="pagination"><a href="/categories/Movies_2_d.html">2</a><a href="/categories/Movies_5_d.html">5</a></div></body></html>`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/categories/Movies.html":
			_, _ = fmt.Fprint(w, page1)
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := New()
	s.Client = ts.Client()
	s.base = ts.URL
	ch, err := s.ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	var totals []int
	for r := range ch {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// Last page number times the cards on page 1.
	if len(totals) != 1 || totals[0] != 10 {
		t.Errorf("totals = %v, want [10]", totals)
	}
}
