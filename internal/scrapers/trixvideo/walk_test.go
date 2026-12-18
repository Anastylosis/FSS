package trixvideo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// walkServer serves listing pages from pages (page n holds pages[n-1], clamped
// past the end) and a detail page per set, except the ids in badDetail (500)
// and badDate (an impossible date). Listing pages in failPages answer 404.
type walkServer struct {
	*httptest.Server
	detailHits atomic.Int32
	listHits   atomic.Int32
}

func newWalkServer(t *testing.T, pages [][]string, failPages, badDetail, badDate map[int]bool) *walkServer {
	t.Helper()
	ws := &walkServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("/tour/updates/", func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/tour/updates/")
		if strings.HasPrefix(name, "page_") {
			ws.listHits.Add(1)
			var n int
			_, _ = fmt.Sscanf(name, "page_%d.html", &n)
			if failPages[n] {
				http.NotFound(w, r)
				return
			}
			idx := min(n, len(pages)) - 1
			for _, id := range pages[idx] {
				_, _ = fmt.Fprintf(w, `<div class="update_details" data-setid="%s"><a href="/tour/updates/set%s.html">Card %s</a>`+
					`<div class="cell update_date">03/01/2020</div></div>`, id, id, id)
			}
			return
		}
		ws.detailHits.Add(1)
		var id int
		_, _ = fmt.Sscanf(name, "set%d.html", &id)
		if badDetail[id] {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		date := "03/01/2020"
		if badDate[id] {
			date = "13/45/2020"
		}
		_, _ = fmt.Fprintf(w, `<div class="update_block"><span class="update_title">Detail %d</span><span class="update_date">%s</span></div>`, id, date)
	})
	ws.Server = httptest.NewServer(mux)
	t.Cleanup(ws.Close)
	return ws
}

func (ws *walkServer) run(t *testing.T, opts scraper.ListOpts) ([]scraper.SceneResult, []scraper.SceneResult) {
	t.Helper()
	s := New(siteByID(t, "dallasdiamondz"))
	s.Client = ws.Client()
	s.baseOverride = ws.URL
	opts.Workers = 1
	ch, err := s.ListScenes(context.Background(), "https://www.dallasdiamondz.com/tour/", opts)
	if err != nil {
		t.Fatal(err)
	}
	var scenes, others []scraper.SceneResult
	for r := range ch {
		if r.Kind == scraper.KindScene {
			scenes = append(scenes, r)
		} else {
			others = append(others, r)
		}
	}
	return scenes, others
}

func ids(rs []scraper.SceneResult) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Scene.ID)
	}
	return out
}

func TestKnownSetEndsWalkAfterItsPage(t *testing.T) {
	ws := newWalkServer(t, [][]string{{"1", "2", "3"}, {"4"}}, nil, nil, nil)
	opts := scraper.ListOpts{KnownScenes: map[scraper.SceneKey]bool{{SiteID: "dallasdiamondz", ID: "2"}: true}}
	scenes, others := ws.run(t, opts)

	if got := strings.Join(ids(scenes), ","); got != "1,3" {
		t.Errorf("scenes = %s, want 1,3 (known 2 skipped, rest of the page kept)", got)
	}
	if got := ws.detailHits.Load(); got != 2 {
		t.Errorf("detail requests = %d, want 2: none for the known set", got)
	}
	if got := ws.listHits.Load(); got != 1 {
		t.Errorf("listing requests = %d, want 1: the walk ends after the page with a known set", got)
	}
	stopped := false
	for _, r := range others {
		stopped = stopped || r.Kind == scraper.KindStoppedEarly
	}
	if !stopped {
		t.Error("no StoppedEarly sent")
	}
}

func TestLateListingFailureStillFetchesCollectedSets(t *testing.T) {
	ws := newWalkServer(t, [][]string{{"1", "2"}, {"3"}, {"4"}}, map[int]bool{3: true}, nil, nil)
	scenes, others := ws.run(t, scraper.ListOpts{})

	if got := strings.Join(ids(scenes), ","); got != "1,2,3" {
		t.Errorf("scenes = %s, want 1,2,3 collected before the page 3 failure", got)
	}
	var errs int
	for _, r := range others {
		if r.Kind == scraper.KindError {
			errs++
		}
		if r.Kind == scraper.KindStoppedEarly {
			t.Error("StoppedEarly after a failed walk")
		}
	}
	if errs != 1 {
		t.Errorf("errors = %d, want 1", errs)
	}
}

func TestFailedDetailKeepsTheSetFromItsCard(t *testing.T) {
	ws := newWalkServer(t, [][]string{{"1", "2"}}, nil, map[int]bool{2: true}, nil)
	scenes, _ := ws.run(t, scraper.ListOpts{})

	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	var bad scraper.SceneResult
	for _, r := range scenes {
		if r.Scene.ID == "2" {
			bad = r
		}
	}
	if bad.Err == nil || !bad.Scene.DetailMissing {
		t.Errorf("set 2: err=%v detailMissing=%v, want both set", bad.Err, bad.Scene.DetailMissing)
	}
	if bad.Scene.Title != "Card 2" || bad.Scene.Date.IsZero() || bad.Scene.SiteID != "dallasdiamondz" {
		t.Errorf("set 2 lost its listing fields: %+v", bad.Scene)
	}
}

func TestUnparseableDateIsReportedAndSceneKept(t *testing.T) {
	ws := newWalkServer(t, [][]string{{"1"}}, nil, nil, map[int]bool{1: true})
	scenes, others := ws.run(t, scraper.ListOpts{})

	if len(scenes) != 1 || scenes[0].Err != nil {
		t.Fatalf("want one clean scene, got %+v", scenes)
	}
	var perr int
	for _, r := range others {
		if r.Kind == scraper.KindError && scraper.Classify(r.Err) == scraper.FailureParse {
			perr++
		}
	}
	if perr != 1 {
		t.Errorf("parse errors = %d, want 1", perr)
	}
}

func TestWalkPastSixtyPages(t *testing.T) {
	var pages [][]string
	for i := 1; i <= 70; i++ {
		pages = append(pages, []string{fmt.Sprint(i)})
	}
	ws := newWalkServer(t, pages, nil, nil, nil)
	scenes, _ := ws.run(t, scraper.ListOpts{})
	if len(scenes) != 70 {
		t.Errorf("got %d scenes, want 70", len(scenes))
	}
}

func TestGatedCardsPageDoesNotEndWalk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "page_1.html"):
			_, _ = fmt.Fprint(w, `<div class="update_details"><a href="/join">Join</a></div>`)
		case strings.HasSuffix(r.URL.Path, "page_2.html"):
			_, _ = fmt.Fprint(w, `<div class="update_details" data-setid="7"><a href="/tour/updates/set7.html">Card 7</a></div>`)
		case strings.Contains(r.URL.Path, "page_"):
			_, _ = fmt.Fprint(w, `<div class="update_details" data-setid="7"><a href="/tour/updates/set7.html">Card 7</a></div>`)
		default:
			_, _ = fmt.Fprint(w, `<span class="update_title">Seven</span>`)
		}
	}))
	defer srv.Close()
	s := New(siteByID(t, "dallasdiamondz"))
	s.Client = srv.Client()
	s.baseOverride = srv.URL
	ch, _ := s.ListScenes(context.Background(), "https://www.dallasdiamondz.com/tour/", scraper.ListOpts{Workers: 1})
	var got []models.Scene
	for r := range ch {
		if r.Kind == scraper.KindScene {
			got = append(got, r.Scene)
		}
	}
	if len(got) != 1 {
		t.Errorf("got %d scenes, want 1 from page 2 behind a gated page 1", len(got))
	}
}
