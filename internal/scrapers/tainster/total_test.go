package tainster

import (
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestSinglePathListingSendsPagerTotal(t *testing.T) {
	ts := newTestServer()
	defer ts.Close()

	var totals []int
	for _, r := range scrape(t, ts, scraper.ListOpts{Workers: 1}) {
		if r.Kind == scraper.KindTotal {
			totals = append(totals, r.Total)
		}
	}
	// Pager's last page (3) times the 2 cards on page 1.
	if len(totals) != 1 || totals[0] != 6 {
		t.Errorf("totals = %v, want [6]", totals)
	}
}
