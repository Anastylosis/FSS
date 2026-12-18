package virtualtaboo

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
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "1":
			_, _ = fmt.Fprint(w, listingHTML)
		case strings.HasPrefix(r.URL.Path, "/video/"):
			_, _ = fmt.Fprint(w, detailHTML)
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer ts.Close()

	ch, err := testScraper(ts).ListScenes(context.Background(), ts.URL+"/videos", scraper.ListOpts{Workers: 1})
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
