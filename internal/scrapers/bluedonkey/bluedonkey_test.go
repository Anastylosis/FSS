package bluedonkey

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestRegisteredSites(t *testing.T) {
	for _, id := range []string{"kimholland", "meidenvanholland", "vurigvlaanderen", "secretcircle"} {
		if newFor(id) == nil {
			t.Errorf("newFor(%q) returned nil", id)
		}
	}
	if newFor("nope") != nil {
		t.Errorf("newFor(unknown) should be nil")
	}
}

func TestMatchesURL(t *testing.T) {
	kh := newFor("kimholland")
	if !kh.MatchesURL("https://www.kimholland.com/videos/") {
		t.Errorf("kimholland should match its own URL")
	}
	if kh.MatchesURL("https://meidenvanholland.nl/sexfilms") {
		t.Errorf("kimholland should not match meidenvanholland")
	}
	mvh := newFor("meidenvanholland")
	if !mvh.MatchesURL("https://meidenvanholland.nl/sexfilms") {
		t.Errorf("meidenvanholland should match its own URL")
	}
}

func TestParseKHListing(t *testing.T) {
	s := newFor("kimholland")
	items := s.parseKHListing(loadFixture(t, "kimholland_list.html"))
	if len(items) != 3 {
		t.Fatalf("got %d items, want 3", len(items))
	}
	first := items[0]
	if first.id != "7297" {
		t.Errorf("id = %q, want 7297", first.id)
	}
	if first.url != "https://www.kimholland.com/video/7297" {
		t.Errorf("url = %q", first.url)
	}
	if !strings.Contains(first.title, "'") || !strings.HasPrefix(first.title, "Give me some pleasure") {
		t.Errorf("title not unescaped/parsed: %q", first.title)
	}
	if first.thumbnail != "https://www.kimholland.com/images/7297/1/550x309.jpg" {
		t.Errorf("thumbnail = %q", first.thumbnail)
	}
}

func TestParseKHDetail(t *testing.T) {
	it := listItem{id: "7275"}
	if err := parseKHDetail(loadFixture(t, "kimholland_detail.html"), &it); err != nil {
		t.Fatal(err)
	}
	if it.title != "Dick addicted dirty talking MILF Sandra" {
		t.Errorf("title = %q", it.title)
	}
	if !strings.HasPrefix(it.desc, "It's that time again") {
		t.Errorf("desc = %q", it.desc)
	}
	if it.thumbnail != "/images/7275/1920x1080.jpg" {
		t.Errorf("thumbnail = %q", it.thumbnail)
	}
}

func TestRunKimHollandEndToEnd(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/videos", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("page") == "2" {
			_, _ = w.Write(loadFixture(t, "kimholland_list_empty.html"))
			return
		}
		_, _ = w.Write(loadFixture(t, "kimholland_list.html"))
	})
	mux.HandleFunc("/video/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(loadFixture(t, "kimholland_detail.html"))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	s := newFor("kimholland")
	s.base = ts.URL
	s.Client = ts.Client()

	scenes := collect(t, s)
	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	sc := scenes[0]
	if sc.SiteID != "kimholland" || sc.Studio != "Kim Holland" {
		t.Errorf("site/studio = %q/%q", sc.SiteID, sc.Studio)
	}
	// Detail page overrides title/desc/thumbnail for every scene.
	if sc.Title != "Dick addicted dirty talking MILF Sandra" {
		t.Errorf("title = %q", sc.Title)
	}
	if !strings.HasPrefix(sc.Description, "It's that time again") {
		t.Errorf("desc = %q", sc.Description)
	}
	if sc.Thumbnail != "/images/7275/1920x1080.jpg" {
		t.Errorf("thumbnail = %q", sc.Thumbnail)
	}
	if sc.URL != ts.URL+"/video/7297" {
		t.Errorf("url = %q", sc.URL)
	}
}

func TestKnownIDEarlyStop(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/videos", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(loadFixture(t, "kimholland_list.html"))
	})
	mux.HandleFunc("/video/", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(loadFixture(t, "kimholland_detail.html"))
	})
	ts := httptest.NewServer(mux)
	defer ts.Close()

	s := newFor("kimholland")
	s.base = ts.URL
	s.Client = ts.Client()

	out, err := s.ListScenes(context.Background(), ts.URL+"/videos", scraper.ListOpts{
		KnownIDs: map[string]bool{"7296": true}, // second card
	})
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	stopped := false
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindStoppedEarly:
			stopped = true
		case scraper.KindError:
			t.Errorf("error: %v", r.Err)
		}
	}
	if !stopped {
		t.Errorf("expected StoppedEarly on known ID")
	}
	if len(scenes) != 2 {
		t.Errorf("got %d scenes before stop, want 2 — the page is finished first", len(scenes))
	}
}

func collect(t *testing.T, s *Scraper) []models.Scene {
	t.Helper()
	out, err := s.ListScenes(context.Background(), s.base, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	return scenes
}

func TestKnownRoundTripKimHolland(t *testing.T) {
	listing := string(loadFixture(t, "kimholland_list.html"))
	page2 := strings.ReplaceAll(listing, "/video/729", "/video/739")
	detail := loadFixture(t, "kimholland_detail.html")

	var mu sync.Mutex
	details := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/videos":
			switch r.URL.Query().Get("page") {
			case "":
				_, _ = w.Write([]byte(listing))
			case "2":
				_, _ = w.Write([]byte(page2))
			default:
				_, _ = w.Write([]byte("<html><body></body></html>"))
			}
		default:
			if strings.HasPrefix(r.URL.Path, "/video/") {
				mu.Lock()
				details[r.URL.Path]++
				mu.Unlock()
				_, _ = w.Write(detail)
				return
			}
			_, _ = w.Write([]byte("<html><body></body></html>"))
		}
	}))
	defer ts.Close()

	s := newFor("kimholland")
	s.base = ts.URL
	s.Client = ts.Client()

	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		mu.Lock()
		clear(details)
		mu.Unlock()
		return s.ListScenes(context.Background(), s.base+"/videos", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	if len(first) != 6 {
		t.Fatalf("first run emitted %d scenes, want 6", len(first))
	}

	// The last run knew first[0]: its detail page must not have been requested.
	mu.Lock()
	defer mu.Unlock()
	if details[strings.TrimPrefix(first[0].URL, s.base)] != 0 {
		t.Errorf("detail requested for known scene %s: %v", first[0].ID, details)
	}
}

func TestFailedDetailMarksSceneAndReports(t *testing.T) {
	list := loadFixture(t, "kimholland_list.html")
	detail := loadFixture(t, "kimholland_detail.html")
	s0 := newFor("kimholland")
	ids := s0.parseKHListing(list)
	if len(ids) < 2 {
		t.Fatal("fixture needs two cards")
	}
	bad := ids[0].id

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/videos" && r.URL.Query().Get("page") == "":
			_, _ = w.Write(list)
		case r.URL.Path == "/videos":
			_, _ = w.Write(loadFixture(t, "kimholland_list_empty.html"))
		case r.URL.Path == "/video/"+bad:
			http.NotFound(w, r)
		default:
			_, _ = w.Write(detail)
		}
	}))
	defer ts.Close()
	s := newFor("kimholland")
	s.base = ts.URL
	s.Client = ts.Client()

	out, err := s.ListScenes(context.Background(), s.base, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	var errs []error
	for r := range out {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
			if r.Err != nil {
				errs = append(errs, r.Err)
			}
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	if len(scenes) != len(ids) {
		t.Fatalf("got %d scenes, want %d", len(scenes), len(ids))
	}
	if len(errs) != 1 {
		t.Fatalf("got %d errors, want 1: %v", len(errs), errs)
	}
	for _, sc := range scenes {
		if sc.DetailMissing != (sc.ID == bad) {
			t.Errorf("scene %s DetailMissing = %v", sc.ID, sc.DetailMissing)
		}
	}
}

// gridServer serves the grid fixtures under the live paths and records what was
// requested.
func gridServer(t *testing.T) (*httptest.Server, func(prefix string) int) {
	t.Helper()
	var mu sync.Mutex
	hits := map[string]int{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		switch p := r.URL.Path; {
		case p == "/sexfilms":
			_, _ = w.Write(loadFixture(t, "meidenvanholland_list.html"))
		case p == "/sexfilms/pagina/2":
			_, _ = w.Write(loadFixture(t, "meidenvanholland_list2.html"))
		case strings.HasPrefix(p, "/sexfilms/") && !strings.Contains(p, "/pagina/"):
			_, _ = w.Write(loadFixture(t, "meidenvanholland_detail.html"))
		case p == "/vurigvlaanderen":
			_, _ = w.Write(loadFixture(t, "vurigvlaanderen_list.html"))
		case p == "/":
			_, _ = w.Write(loadFixture(t, "secretcircle_list.html"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return ts, func(prefix string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for p, c := range hits {
			if strings.HasPrefix(p, prefix) {
				n += c
			}
		}
		return n
	}
}

func gridScraper(ts *httptest.Server, siteID, path string) *Scraper {
	s := newFor(siteID)
	s.Client = ts.Client()
	s.listURL = ts.URL + path
	return s
}

func TestGridMeidenVanHolland(t *testing.T) {
	ts, hits := gridServer(t)
	s := gridScraper(ts, "meidenvanholland", "/sexfilms")
	scenes := collect(t, s)
	var ids []string
	for _, sc := range scenes {
		ids = append(ids, sc.ID)
	}
	// The webcam tile and the HollandschePassie film are not scenes, and the
	// walk ends on the pager's last page.
	if !slices.Equal(ids, []string{"149157", "149051", "146680"}) {
		t.Fatalf("ids = %v", ids)
	}
	if hits("/sexfilms/pagina/") != 1 {
		t.Errorf("fetched %d pages past the first, want 1", hits("/sexfilms/pagina/"))
	}
	sc := scenes[0]
	if sc.Title != "Tina's hete kerstengeltjes trio" || sc.Duration != 28*60 || sc.Date.Format("2006-01-02") != "2026-12-26" {
		t.Errorf("title/duration/date = %q/%d/%v", sc.Title, sc.Duration, sc.Date)
	}
	if sc.URL != ts.URL+"/sexfilms/tinas-hete-kerstengeltjes-trio" || sc.StudioURL != "https://meidenvanholland.nl" {
		t.Errorf("url/studio url = %q/%q", sc.URL, sc.StudioURL)
	}
	if sc.Thumbnail != "https://cdns.imctransfer.com/static_01/149000/149157/image_midi_9.jpg" ||
		sc.Preview != "https://cdns.imctransfer.com/static_01/149000/149157/preview_1024.mp4" {
		t.Errorf("thumbnail/preview = %q/%q", sc.Thumbnail, sc.Preview)
	}
	if !strings.HasPrefix(sc.Description, "Twee hete kerstengeltjes") {
		t.Errorf("description = %q", sc.Description)
	}
	if !slices.Equal(sc.Performers, []string{"Valentina Bianco", "Jose Lu", "Hete Tina"}) {
		t.Errorf("performers = %v", sc.Performers)
	}
	if len(sc.Tags) != 13 || sc.Tags[3] != "Trio Met Twee Vrouwen" {
		t.Errorf("tags = %v", sc.Tags)
	}
}

func TestGridSitesWithoutScenePages(t *testing.T) {
	ts, hits := gridServer(t)
	for _, tc := range []struct{ siteID, path, id, title, url, studioURL, date string }{
		{"vurigvlaanderen", "/vurigvlaanderen", "149199", "Uno, dos, trio les voor Kelly", "/vurigvlaanderen/lid-worden?v=149199", "https://vurigvlaanderen.be", "2026-12-23"},
		{"secretcircle", "/", "148813", "Huisgenoten nog steeds hitsig", "/lid-worden?v=148813", "https://secretcircle.com", "0001-01-01"},
	} {
		scenes := collect(t, gridScraper(ts, tc.siteID, tc.path))
		if len(scenes) != 2 {
			t.Fatalf("%s: got %d scenes, want 2", tc.siteID, len(scenes))
		}
		sc := scenes[0]
		if sc.ID != tc.id || sc.SiteID != tc.siteID || sc.Title != tc.title || sc.URL != ts.URL+tc.url || sc.StudioURL != tc.studioURL {
			t.Errorf("%s: %+v", tc.siteID, sc)
		}
		if sc.Duration == 0 || sc.Thumbnail == "" || sc.DetailMissing || sc.Date.Format("2006-01-02") != tc.date {
			t.Errorf("%s: duration=%d thumbnail=%q detailMissing=%v date=%v", tc.siteID, sc.Duration, sc.Thumbnail, sc.DetailMissing, sc.Date)
		}
	}
	if hits("/lid-worden")+hits("/vurigvlaanderen/lid-worden") != 0 {
		t.Error("the join page was fetched as a scene page")
	}
}

func TestGridKnownRoundTrip(t *testing.T) {
	ts, hits := gridServer(t)
	s := gridScraper(ts, "meidenvanholland", "/sexfilms")
	first := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), ts.URL+"/sexfilms", o)
	}, scraper.ListOpts{})
	if len(first) != 3 {
		t.Fatalf("first run emitted %d scenes, want 3", len(first))
	}
	if n := hits(strings.TrimPrefix(first[0].URL, ts.URL)); n != 1 {
		t.Errorf("known scene's page requested %d times, want 1", n)
	}
}

func TestGridProblemsAreReported(t *testing.T) {
	card := func(href, img, date string) string {
		return `<a class="mvh-vcard" href="` + href + `">` + img + `<span class="mvh-vcard__title">T</span><span class="mvh-vcard__date">` + date + `</span></a>`
	}
	const img = `<img src="https://cdns.imctransfer.com/static_01/1000/1234/image_midi_9.jpg">`
	for _, tc := range []struct {
		name, listing, detail string
		scenes, errs          int
		missing               bool
	}{
		{"empty listing", `<html></html>`, "", 0, 1, false},
		{"no video number", card("/sexfilms/a", "", "26.12.2026"), "", 0, 1, false},
		{"unreadable date", card("/sexfilms/a", img, "26-XII-2026"), `<p class="mvh-vdesc">D</p>`, 1, 1, false},
		{"changed scene page", card("/sexfilms/a", img, "26.12.2026"), `<html></html>`, 1, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sexfilms" {
					_, _ = w.Write([]byte(tc.listing))
					return
				}
				_, _ = w.Write([]byte(tc.detail))
			}))
			defer ts.Close()
			out, err := gridScraper(ts, "meidenvanholland", "/sexfilms").ListScenes(context.Background(), "", scraper.ListOpts{})
			if err != nil {
				t.Fatal(err)
			}
			scenes, errs := 0, 0
			for r := range out {
				if r.Kind == scraper.KindScene {
					scenes++
					if r.Scene.DetailMissing != tc.missing {
						t.Errorf("DetailMissing = %v", r.Scene.DetailMissing)
					}
				}
				if r.Err != nil {
					errs++
					if scraper.Classify(r.Err) != scraper.FailureParse {
						t.Errorf("error %v is not a parse failure", r.Err)
					}
				}
			}
			if scenes != tc.scenes || errs != tc.errs {
				t.Errorf("scenes=%d errors=%d, want %d and %d", scenes, errs, tc.scenes, tc.errs)
			}
		})
	}
}
