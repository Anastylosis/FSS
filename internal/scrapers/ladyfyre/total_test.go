package ladyfyre

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestListingSendsPagerTotal(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "movies_1_d"):
			_, _ = w.Write([]byte(strings.ReplaceAll(listingHTML, "https://www.ladyfyre.com", "")))
		case strings.Contains(r.URL.Path, "/updates/"):
			_, _ = w.Write([]byte(detailHTML))
		default:
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
	defer ts.Close()
	s := &Scraper{client: ts.Client(), baseOverride: ts.URL}

	ch, err := s.ListScenes(context.Background(), ts.URL+"/tour/", scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	var totals []int
	for r := range ch {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// Pager's last page (3) times the 2 cards on page 1.
	if len(totals) != 1 || totals[0] != 6 {
		t.Errorf("totals = %v, want [6]", totals)
	}
}
