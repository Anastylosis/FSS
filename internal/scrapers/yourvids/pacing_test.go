package yourvids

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
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Hit()
		if strings.HasPrefix(r.URL.Path, "/api/creators/") {
			resp := apiResponse{Success: true, Data: apiData{
				Videos: []apiVideo{
					{ID: 1, Title: "One", VideoURL: ts.URL + "/vids/one", CreatedAt: "2026-04-14 10:00:00"},
					{ID: 2, Title: "Two", VideoURL: ts.URL + "/vids/two", CreatedAt: "2026-04-14 10:00:00"},
				},
				Pagination: apiPagination{CurrentPage: 1, PerPage: 20, Total: 2, TotalPages: 1},
			}}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		_, _ = w.Write([]byte(`<div class="rich-text-content">d</div>`))
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), apiBase: ts.URL}
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		for _, slug := range []string{"one", "two"} {
			ch, err := s.ListScenes(ctx, "https://yourvids.com/creators/"+slug, scraper.ListOpts{Workers: 2, Delay: 150 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			if errs := testutil.Drain(ch); len(errs) > 0 {
				t.Fatal(errs)
			}
		}
	})
}
