package loyalfans

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// The session POST and page 1 each take a slot of the run's pacer, so a
// marketplace run's creators never go out back to back.
func TestEveryRequestTakesAPacerSlot(t *testing.T) {
	var hits testutil.RequestCounter
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Hit()
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v2/system-status" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
			return
		}
		var req searchRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_ = json.NewEncoder(w).Encode(searchResponse{Success: true, Data: makeVideos(req.Query, 2)})
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	testutil.AssertOneSlotPerRequest(t, 150*time.Millisecond, &hits, func(ctx context.Context) {
		for _, slug := range []string{"one", "two"} {
			ch, err := s.ListScenes(ctx, ts.URL+"/"+slug, scraper.ListOpts{Delay: 150 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			if errs := testutil.Drain(ch); len(errs) > 0 {
				t.Fatal(errs)
			}
		}
	})
}
