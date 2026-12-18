package pinupfiles

import (
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestListingSendsPagerTotal(t *testing.T) {
	ts := newTestServer(t)
	s := New()
	s.base = ts.URL
	s.Client = ts.Client()

	var totals []int
	for _, r := range collect(t, s, ts.URL+"/", scraper.ListOpts{}) {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// Highest /categories/movies/N/latest/ link times the 2 video cards on page 1.
	if len(totals) != 1 || totals[0] != 306 {
		t.Errorf("totals = %v, want [306]", totals)
	}
}
