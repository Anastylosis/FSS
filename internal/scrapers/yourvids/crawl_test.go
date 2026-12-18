package yourvids

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func apiServer(t *testing.T, pages map[string]apiResponse, detail func(w http.ResponseWriter, r *http.Request)) *httptest.Server {
	t.Helper()
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/creators/c/videos" {
			resp, ok := pages[r.URL.Query().Get("page")]
			if !ok {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			resp.Data.Videos = append([]apiVideo(nil), resp.Data.Videos...)
			for i := range resp.Data.Videos {
				resp.Data.Videos[i].VideoURL = ts.URL + "/vids/" + fmt.Sprint(resp.Data.Videos[i].ID)
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
		detail(w, r)
	}))
	return ts
}

func videos(ids ...int) []apiVideo {
	var v []apiVideo
	for _, id := range ids {
		v = append(v, apiVideo{ID: id, Title: fmt.Sprint("T", id), CreatorName: "C", Duration: "5:00", Price: "5.00", CreatedAt: "2026-04-15 10:00:00"})
	}
	return v
}

func drain(t *testing.T, ts *httptest.Server, opts scraper.ListOpts) []scraper.SceneResult {
	t.Helper()
	s := &Scraper{client: ts.Client(), apiBase: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/creators/c", opts)
	if err != nil {
		t.Fatal(err)
	}
	var all []scraper.SceneResult
	for r := range ch {
		all = append(all, r)
	}
	return all
}

func TestKnownFirstOnPageStillFinishesPage(t *testing.T) {
	var details atomic.Int32
	ts := apiServer(t, map[string]apiResponse{"1": {Success: true, Data: apiData{Videos: videos(3, 2, 1)}}},
		func(w http.ResponseWriter, _ *http.Request) { details.Add(1); _, _ = w.Write([]byte("<html></html>")) })
	defer ts.Close()

	res := drain(t, ts, scraper.ListOpts{Workers: 1, KnownIDs: map[string]bool{"3": true}})
	scenes, stopped := 0, false
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if scenes != 2 || !stopped || details.Load() != 2 {
		t.Errorf("scenes = %d stopped = %v details = %d, want 2, true, 2", scenes, stopped, details.Load())
	}
}

func TestFailedDetailIsOneMarkedScene(t *testing.T) {
	ts := apiServer(t, map[string]apiResponse{"1": {Success: true, Data: apiData{Videos: videos(1, 2)}}},
		func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/2") {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			_, _ = w.Write([]byte("<html></html>"))
		})
	defer ts.Close()

	res := drain(t, ts, scraper.ListOpts{Workers: 1})
	scenes, errs, marked := 0, 0, 0
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
			if r.Scene.DetailMissing && r.Err != nil {
				marked++
			}
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 2 || marked != 1 || errs != 0 {
		t.Errorf("scenes = %d marked = %d errors = %d, want 2, 1, 0", scenes, marked, errs)
	}
}

func TestLateListingFailureKeepsEarlierScenes(t *testing.T) {
	ts := apiServer(t, map[string]apiResponse{"1": {Success: true, Data: apiData{Videos: videos(1, 2), Pagination: apiPagination{HasMore: true}}}},
		func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html></html>")) })
	defer ts.Close()

	res := drain(t, ts, scraper.ListOpts{Workers: 1})
	scenes, errs := 0, 0
	for _, r := range res {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 2 || errs != 1 {
		t.Errorf("scenes = %d errors = %d, want 2 and 1", scenes, errs)
	}
}

func TestEmptyStorefrontIsQuiet(t *testing.T) {
	ts := apiServer(t, map[string]apiResponse{"1": {Success: true}}, func(http.ResponseWriter, *http.Request) {})
	defer ts.Close()
	for _, r := range drain(t, ts, scraper.ListOpts{}) {
		t.Errorf("unexpected result %v", r.Kind)
	}
}
