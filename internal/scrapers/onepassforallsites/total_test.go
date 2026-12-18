package onepassforallsites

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
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/episode/"):
			var id int
			_, _ = fmt.Sscanf(r.URL.Path, "/episode/%d/", &id)
			_, _ = fmt.Fprintf(w, detailTpl, id, id, id, id)
		case r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, buildListingPage(ts.URL, []int{1, 2, 3, 4, 5}),
				`<a href="/scenes?page=2">2</a><a href="/scenes?page=4">4</a>`)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	var totals []int
	for r := range ch {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// Pager's last page (4) times the 5 cards on page 1.
	if len(totals) != 1 || totals[0] != 20 {
		t.Errorf("totals = %v, want [20]", totals)
	}
}
