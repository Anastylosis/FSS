package manyvids

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// Page 1 and every detail take a slot of the run's pacer, so a marketplace
// run's creators never go out back to back.
func TestEveryRequestTakesAPacerSlot(t *testing.T) {
	var hits testutil.RequestCounter
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Hit()
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/store/videos/") {
			cid := strings.TrimPrefix(r.URL.Path, "/store/videos/")
			_ = json.NewEncoder(w).Encode(listResponse{StatusCode: 200,
				Data:       []listItem{{ID: cid + "1"}, {ID: cid + "2"}},
				Pagination: pagination{TotalPages: 1, CurrentPage: 1}})
			return
		}
		id := r.URL.Path[strings.LastIndexByte(r.URL.Path, '/')+1:]
		_ = json.NewEncoder(w).Encode(detailResponse{StatusCode: 200, Data: detailItem{ID: id, Title: "t" + id,
			Model: mvModel{DisplayName: "A"}, Price: mvPrice{Regular: "9.99"}, LaunchDate: "2026-01-01T00:00:00Z"}})
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL, siteBase: defaultSiteBase}
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		for _, u := range []string{
			"https://www.manyvids.com/Profile/101/one/Store/Videos",
			"https://www.manyvids.com/Profile/202/two/Store/Videos",
		} {
			ch, err := s.ListScenes(ctx, u, scraper.ListOpts{Workers: 2, Delay: 150 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			if errs := testutil.Drain(ch); len(errs) > 0 {
				t.Fatal(errs)
			}
		}
	})
}
