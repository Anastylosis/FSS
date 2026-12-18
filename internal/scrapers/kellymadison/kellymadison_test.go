package kellymadison

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

// collect drains the channel into scenes, failing on any error result.
func collect(t *testing.T, ch <-chan scraper.SceneResult) []models.Scene {
	t.Helper()
	var scenes []models.Scene
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			t.Fatalf("unexpected error result: %v", r.Err)
		}
	}
	return scenes
}

// ---- Fidelity CMS ----

func TestFidelityListScenes(t *testing.T) {
	listing := readFixture(t, "fidelity_listing.html")
	detail := readFixture(t, "fidelity_detail.html")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes" && r.URL.Query().Get("page") == "":
			// first page → serve listing
			_, _ = w.Write(listing)
		case r.URL.Path == "/episodes":
			// page=2 etc → empty page to terminate pagination
			_, _ = w.Write([]byte("<html><body></body></html>"))
		case strings.HasPrefix(r.URL.Path, "/episodes/"):
			_, _ = w.Write(detail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := newFor("pornfidelity")
	s.Client = srv.Client()
	s.base = srv.URL

	ch, err := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := collect(t, ch)

	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}

	// Newest-first order: first card is episode 519065870.
	sc := scenes[0]
	if sc.ID != "519065870" {
		t.Errorf("ID = %q, want 519065870", sc.ID)
	}
	if sc.SiteID != "pornfidelity" {
		t.Errorf("SiteID = %q, want pornfidelity", sc.SiteID)
	}
	if sc.Studio != "Porn Fidelity" {
		t.Errorf("Studio = %q, want Porn Fidelity", sc.Studio)
	}
	if sc.Title != "Fill'er Up w/ Love 2" {
		t.Errorf("Title = %q", sc.Title)
	}
	if sc.URL != srv.URL+"/episodes/519065870" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Duration != 81*60 {
		t.Errorf("Duration = %d, want %d", sc.Duration, 81*60)
	}
	if sc.Date.Format("2006-01-02") != "2026-06-19" {
		t.Errorf("Date = %v, want 2026-06-19", sc.Date)
	}
	if sc.Thumbnail == "" {
		t.Error("Thumbnail is empty")
	}
	// Performers come from the detail page actor array.
	if got := strings.Join(sc.Performers, ","); got != "Madison,Kloe Love" {
		t.Errorf("Performers = %q, want Madison,Kloe Love", got)
	}
	// og:description (full) should win over the listing description.
	if !strings.HasPrefix(sc.Description, "What can we say? Kloe wanted more") {
		t.Errorf("Description = %q", sc.Description)
	}

	if scenes[1].ID != "803446345" {
		t.Errorf("second scene ID = %q, want 803446345", scenes[1].ID)
	}
}

func TestFidelityKnownIDsEarlyStop(t *testing.T) {
	listing := readFixture(t, "fidelity_listing.html")

	detailHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes":
			_, _ = w.Write(listing)
		case strings.HasPrefix(r.URL.Path, "/episodes/"):
			detailHits++
			_, _ = w.Write([]byte("<html></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := newFor("teenfidelity")
	s.Client = srv.Client()
	s.base = srv.URL

	// Mark the first card as known. It costs no detail fetch, but the rest of
	// the page is already in hand and is emitted before the walk stops.
	ch, err := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{
		KnownIDs: map[string]bool{"519065870": true},
	})
	if err != nil {
		t.Fatal(err)
	}
	scenes := collect(t, ch)
	if len(scenes) != 1 {
		t.Fatalf("got %d scenes, want 1 (the other card on the page)", len(scenes))
	}
	if scenes[0].ID == "519065870" {
		t.Error("the known card must not be emitted")
	}
	// The known first card costs no detail fetch (it becomes a stub); only the
	// second, unknown card is enriched.
	if detailHits != 1 {
		t.Errorf("detail fetched %d times, want 1 (only the unknown card)", detailHits)
	}
}

// ---- Ultra CMS ----

func TestUltraListScenes(t *testing.T) {
	search := readFixture(t, "ultra_search.json")
	detail := readFixture(t, "ultra_detail.html")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes/search" && r.URL.Query().Get("page") == "1":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(search)
		case r.URL.Path == "/episodes/search":
			// page>=2 → empty catalogue to terminate
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"status":"success","total":0,"html":""}`))
		case strings.HasPrefix(r.URL.Path, "/episodes/"):
			_, _ = w.Write(detail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := newFor("8kmilfs")
	s.Client = srv.Client()
	s.base = srv.URL
	s.catalogueBase = srv.URL

	ch, err := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := collect(t, ch)

	// The fixture catalogue has 8KM and 8KT cards; 8kmilfs keeps only 8KM.
	if len(scenes) != 1 {
		t.Fatalf("got %d scenes, want 1 (8KM only)", len(scenes))
	}
	sc := scenes[0]
	if sc.ID != "8KM/36" {
		t.Errorf("ID = %q, want 8KM/36", sc.ID)
	}
	if sc.SiteID != "8kmilfs" {
		t.Errorf("SiteID = %q, want 8kmilfs", sc.SiteID)
	}
	if sc.Studio != "8K MILFs" {
		t.Errorf("Studio = %q, want 8K MILFs", sc.Studio)
	}
	if sc.Title != "Sweet Swan! 🦢" {
		t.Errorf("Title = %q", sc.Title)
	}
	if sc.URL != srv.URL+"/episodes/8KM/36" {
		t.Errorf("URL = %q", sc.URL)
	}
	// Runtime from listing card: 57 mins → 3420s.
	if sc.Duration != 57*60 {
		t.Errorf("Duration = %d, want %d", sc.Duration, 57*60)
	}
	if sc.Date.Format("01-02") != "06-17" {
		t.Errorf("Date = %v, want month-day 06-17", sc.Date)
	}
	if got := strings.Join(sc.Performers, ","); got != "Brandi Swan" {
		t.Errorf("Performers = %q, want Brandi Swan", got)
	}
	if !strings.HasPrefix(sc.Description, "Sexy Brandi Swan is here to show you true passion") {
		t.Errorf("Description = %q", sc.Description)
	}
	if sc.Thumbnail == "" {
		t.Error("Thumbnail is empty")
	}
}

func TestUltraPrefixFiltering(t *testing.T) {
	search := readFixture(t, "ultra_search.json")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes/search" && r.URL.Query().Get("page") == "1":
			_, _ = w.Write(search)
		case r.URL.Path == "/episodes/search":
			_, _ = w.Write([]byte(`{"total":0,"html":""}`))
		case strings.HasPrefix(r.URL.Path, "/episodes/"):
			_, _ = w.Write([]byte("<html></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 8kteens keeps only the 8KT card from the same fixture.
	s := newFor("8kteens")
	s.Client = srv.Client()
	s.base = srv.URL
	s.catalogueBase = srv.URL

	ch, err := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := collect(t, ch)
	if len(scenes) != 1 {
		t.Fatalf("got %d scenes, want 1 (8KT only)", len(scenes))
	}
	if !strings.HasPrefix(scenes[0].ID, "8KT/") {
		t.Errorf("ID = %q, want 8KT/ prefix", scenes[0].ID)
	}
}

func TestMatchesURL(t *testing.T) {
	cases := []struct {
		site string
		url  string
		want bool
	}{
		{"pornfidelity", "https://www.pornfidelity.com/", true},
		{"pornfidelity", "https://pornfidelity.com/episodes", true},
		{"pornfidelity", "https://www.teenfidelity.com/", false},
		{"5kporn", "https://www.5kporn.com/episodes/5KP/1", true},
		{"5kporn", "https://www.8kmilfs.com/", false},
		{"8kmilfs", "https://www.8kmilfs.com/episodes", true},
	}
	for _, c := range cases {
		s := newFor(c.site)
		if got := s.MatchesURL(c.url); got != c.want {
			t.Errorf("%s.MatchesURL(%q) = %v, want %v", c.site, c.url, got, c.want)
		}
	}
}

func TestRegistration(t *testing.T) {
	for _, cfg := range sites {
		if _, err := scraper.ForID(cfg.SiteID); err != nil {
			t.Errorf("site %q not registered: %v", cfg.SiteID, err)
		}
	}
}

func TestFidelityFailedDetailIsReported(t *testing.T) {
	listing := readFixture(t, "fidelity_listing.html")
	detail := readFixture(t, "fidelity_detail.html")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes" && r.URL.Query().Get("page") == "":
			_, _ = w.Write(listing)
		case r.URL.Path == "/episodes":
			_, _ = w.Write([]byte("<html><body></body></html>"))
		case r.URL.Path == "/episodes/803446345":
			http.NotFound(w, r)
		default:
			_, _ = w.Write(detail)
		}
	}))
	defer srv.Close()

	s := newFor("pornfidelity")
	s.Client = srv.Client()
	s.base = srv.URL

	ch, err := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var missing, full, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			if r.Scene.DetailMissing {
				missing++
				if r.Err == nil || r.Scene.ID != "803446345" || r.Scene.Title == "" {
					t.Errorf("degraded scene = %+v, err = %v; want the listing fields and the error", r.Scene, r.Err)
				}
			} else {
				full++
			}
		case scraper.KindError:
			errs++
		}
	}
	if missing != 1 || full != 1 || errs != 0 {
		t.Errorf("degraded = %d, full = %d, errors = %d, want 1, 1 and 0", missing, full, errs)
	}
}

// A page whose details all fail must not end the walk (both walks keep the
// listing-only scenes and go on).
func TestFidelityWalkContinuesAfterFailedDetails(t *testing.T) {
	listing := readFixture(t, "fidelity_listing.html")
	page2 := []byte(`<a href="https://x/episodes/111" class="video-card">`)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes" && r.URL.Query().Get("page") == "":
			_, _ = w.Write(listing)
		case r.URL.Path == "/episodes" && r.URL.Query().Get("page") == "2":
			_, _ = w.Write(page2)
		case r.URL.Path == "/episodes":
			_, _ = w.Write([]byte("<html></html>"))
		case r.URL.Path == "/episodes/111":
			_, _ = w.Write([]byte("<html></html>"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	s := newFor("pornfidelity")
	s.Client = srv.Client()
	s.base = srv.URL

	ch, _ := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{})
	ids := map[string]bool{}
	for r := range ch {
		if r.Kind == scraper.KindScene {
			ids[r.Scene.ID] = true
		}
	}
	if len(ids) != 3 || !ids["111"] {
		t.Errorf("scene IDs = %v, want both page-1 cards (details failed) and page 2's 111", ids)
	}
}

func TestFidelityKnownByKnownScenes(t *testing.T) {
	listing := readFixture(t, "fidelity_listing.html")
	detailHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes":
			_, _ = w.Write(listing)
		case strings.HasPrefix(r.URL.Path, "/episodes/"):
			detailHits++
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
	defer srv.Close()

	s := newFor("teenfidelity")
	s.Client = srv.Client()
	s.base = srv.URL

	// Only KnownScenes is set, as for a studio whose scenes span site IDs.
	ch, _ := s.ListScenes(context.Background(), srv.URL+"/", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "teenfidelity", ID: "519065870"}: true},
	})
	var ids []string
	stopped := false
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if len(ids) != 1 || ids[0] != "803446345" || !stopped || detailHits != 1 {
		t.Errorf("ids = %v, stopped = %v, detail fetches = %d; want [803446345], true, 1", ids, stopped, detailHits)
	}
}

// ---- Ultra CMS walk ----

func ultraCard(id string) string {
	return "<!-- BEGIN an episode -->\n<a href=\"/episodes/" + id + "\">x</a>\n<!-- END an episode -->"
}

func ultraPage(ids ...string) string {
	var b strings.Builder
	for _, id := range ids {
		b.WriteString(ultraCard(id))
	}
	j, _ := json.Marshal(map[string]any{"total": len(ids), "html": b.String()})
	return string(j)
}

func ultraServer(t *testing.T, pages func(page string) string, detailHits *atomic.Int32, failDetail bool) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/episodes/search":
			_, _ = w.Write([]byte(pages(r.URL.Query().Get("page"))))
		case strings.HasPrefix(r.URL.Path, "/episodes/"):
			detailHits.Add(1)
			if failDetail {
				http.Error(w, "no", http.StatusNotFound)
				return
			}
			_, _ = w.Write([]byte("<html></html>"))
		}
	}))
}

func runUltraTest(t *testing.T, srv *httptest.Server, site string, opts scraper.ListOpts) (scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	s := newFor(site)
	s.Client = srv.Client()
	s.base = srv.URL
	s.catalogueBase = srv.URL
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ch, _ := s.ListScenes(ctx, srv.URL+"/", opts)
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	if ctx.Err() != nil {
		t.Fatal("walk did not end")
	}
	return scenes, errs, stopped
}

func TestUltraKnownScenesFinishPage(t *testing.T) {
	var hits atomic.Int32
	srv := ultraServer(t, func(p string) string {
		if p == "1" {
			return ultraPage("8KM/3", "8KM/2", "8KM/1")
		}
		return ultraPage("8KM/0")
	}, &hits, false)
	defer srv.Close()

	scenes, errs, stopped := runUltraTest(t, srv, "8kmilfs", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "8kmilfs", ID: "8KM/2"}: true},
	})
	var ids []string
	for _, r := range scenes {
		ids = append(ids, r.Scene.ID)
	}
	if len(errs) != 0 || !stopped || len(ids) != 2 || hits.Load() != 2 {
		t.Errorf("ids = %v, errors = %v, stopped = %v, detail fetches = %d; want 8KM/3 and 8KM/1, no errors, stopped, 2", ids, errs, stopped, hits.Load())
	}
}

func TestUltraFailedDetailKeepsMarkedScene(t *testing.T) {
	var hits atomic.Int32
	srv := ultraServer(t, func(p string) string {
		if p == "1" {
			return ultraPage("8KM/1")
		}
		return ultraPage()
	}, &hits, true)
	defer srv.Close()

	scenes, errs, _ := runUltraTest(t, srv, "8kmilfs", scraper.ListOpts{})
	if len(errs) != 0 || len(scenes) != 1 || !scenes[0].Scene.DetailMissing || scenes[0].Err == nil {
		t.Errorf("scenes = %+v, errors = %v; want one scene marked detail-missing with its error", scenes, errs)
	}
}

func TestUltraClampedCatalogueEnds(t *testing.T) {
	for name, ids := range map[string][]string{"own brand": {"8KM/1"}, "other brand": {"8KT/1"}} {
		t.Run(name, func(t *testing.T) {
			var hits atomic.Int32
			srv := ultraServer(t, func(string) string { return ultraPage(ids...) }, &hits, false)
			defer srv.Close()
			runUltraTest(t, srv, "8kmilfs", scraper.ListOpts{})
		})
	}
}

func TestUltraSkipsPagesOfOtherBrands(t *testing.T) {
	var hits atomic.Int32
	srv := ultraServer(t, func(p string) string {
		switch p {
		case "1", "2", "3", "4":
			return ultraPage("8KT/" + p)
		case "5":
			return ultraPage("8KM/9")
		}
		return ultraPage()
	}, &hits, false)
	defer srv.Close()

	scenes, errs, _ := runUltraTest(t, srv, "8kmilfs", scraper.ListOpts{})
	if len(errs) != 0 || len(scenes) != 1 || scenes[0].Scene.ID != "8KM/9" {
		t.Errorf("scenes = %+v, errors = %v; want only 8KM/9", scenes, errs)
	}
}

func TestUltraUnparsableCardsAreAnError(t *testing.T) {
	var hits atomic.Int32
	srv := ultraServer(t, func(string) string {
		j, _ := json.Marshal(map[string]any{"total": 5, "html": "<!-- BEGIN an episode -->nothing<!-- END an episode -->"})
		return string(j)
	}, &hits, false)
	defer srv.Close()

	scenes, errs, _ := runUltraTest(t, srv, "8kmilfs", scraper.ListOpts{})
	if len(scenes) != 0 || len(errs) != 1 {
		t.Errorf("scenes = %d, errors = %v; want 0 scenes and one error", len(scenes), errs)
	}
}

func TestUltraEmptyFirstPageIsAnError(t *testing.T) {
	var hits atomic.Int32
	srv := ultraServer(t, func(string) string { return ultraPage() }, &hits, false)
	defer srv.Close()

	_, errs, _ := runUltraTest(t, srv, "8kmilfs", scraper.ListOpts{})
	if len(errs) != 1 {
		t.Errorf("errors = %v, want one", errs)
	}
}
