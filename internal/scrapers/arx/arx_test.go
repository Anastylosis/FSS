package arx

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("reading fixture %s: %v", name, err)
	}
	return b
}

func siteByID(t *testing.T, id string) siteConfig {
	t.Helper()
	for _, c := range sites {
		if c.SiteID == id {
			return c
		}
	}
	t.Fatalf("no site %q", id)
	return siteConfig{}
}

func TestSites(t *testing.T) {
	if len(sites) != 10 {
		t.Fatalf("got %d sites, want 10", len(sites))
	}
	ids := map[string]bool{}
	for _, c := range sites {
		if c.SiteID == "" || c.Domain == "" || c.StudioName == "" {
			t.Errorf("incomplete config: %+v", c)
		}
		if ids[c.SiteID] {
			t.Errorf("duplicate SiteID %q", c.SiteID)
		}
		ids[c.SiteID] = true
	}
}

func TestMatchesURL(t *testing.T) {
	s := newScraper(siteByID(t, "honeytrans"))
	cases := []struct {
		url   string
		match bool
	}{
		{"https://honeytrans.com/", true},
		{"https://www.honeytrans.com/scenes", true},
		{"http://honeytrans.com/scenes/1310/x", true},
		{"https://japanlust.com/", false},
		{"", false},
	}
	for _, c := range cases {
		if got := s.MatchesURL(c.url); got != c.match {
			t.Errorf("MatchesURL(%q) = %v, want %v", c.url, got, c.match)
		}
	}
}

func TestNoCrossMatching(t *testing.T) {
	for _, a := range sites {
		s := newScraper(a)
		for _, b := range sites {
			if a.SiteID == b.SiteID {
				continue
			}
			if u := "https://" + b.Domain + "/"; s.MatchesURL(u) {
				t.Errorf("%s wrongly matches %s", a.SiteID, u)
			}
		}
	}
}

// ---- sitemap ----

// The sitemap lists model and category pages alongside scenes; only the scene
// entries are enumerated.
func TestFetchSitemapKeepsOnlyScenes(t *testing.T) {
	sm := readFixture(t, "sitemap.xml")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/xml")
		_, _ = w.Write(sm)
	}))
	defer srv.Close()

	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	s.base = srv.URL

	refs, err := s.fetchSitemap(context.Background())
	if err != nil {
		t.Fatalf("fetchSitemap: %v", err)
	}
	if len(refs) != 3 {
		t.Fatalf("got %d refs, want 3 (the model entry must be dropped)", len(refs))
	}
	if refs[0].id != "1310" {
		t.Errorf("refs[0].id = %q, want 1310", refs[0].id)
	}
	for _, r := range refs {
		if !strings.Contains(r.url, "/scenes/") {
			t.Errorf("non-scene url kept: %q", r.url)
		}
	}
}

func TestFetchSitemapDedupes(t *testing.T) {
	body := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
<url><loc>https://honeytrans.com/scenes/1/a</loc></url>
<url><loc>https://honeytrans.com/scenes/1/a</loc></url>
<url><loc>https://honeytrans.com/scenes/2/b</loc></url>
</urlset>`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	s.base = srv.URL

	refs, err := s.fetchSitemap(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 {
		t.Errorf("got %d refs, want 2", len(refs))
	}
}

// ---- detail ----

func newDetailScraper(t *testing.T, body []byte) (*Scraper, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	return s, srv
}

func TestToScene(t *testing.T) {
	s, srv := newDetailScraper(t, readFixture(t, "detail.html"))
	now := time.Now().UTC()

	sc, err := s.toScene(context.Background(), "https://honeytrans.com", sceneRef{id: "1310", url: srv.URL + "/scenes/1310/x"}, now)
	if err != nil {
		t.Fatal(err)
	}

	if sc.ID != "1310" {
		t.Errorf("ID = %q", sc.ID)
	}
	if sc.SiteID != "honeytrans" || sc.Studio != "Honey Trans" {
		t.Errorf("SiteID = %q, Studio = %q", sc.SiteID, sc.Studio)
	}
	if sc.Title != "Latina Transsexual Returns To Toy Ass And Stroke Cock" {
		t.Errorf("Title = %q", sc.Title)
	}
	// Entities must be decoded — og:description carries &#x27;.
	if strings.Contains(sc.Description, "&#") {
		t.Errorf("Description still holds entities: %q", sc.Description)
	}
	want := time.Date(2021, time.January, 8, 0, 0, 0, 0, time.UTC)
	if !sc.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", sc.Date, want)
	}
	if !slices.Equal(sc.Performers, []string{"Guilhermina Johansen"}) {
		t.Errorf("Performers = %v", sc.Performers)
	}
	wantCats := []string{"Shemale Latina", "Shemale Lingerie", "Shemale Masturbation", "Shemale Toys"}
	if !slices.Equal(sc.Categories, wantCats) {
		t.Errorf("Categories = %v, want %v", sc.Categories, wantCats)
	}
}

// The page renders a related-scenes rail whose cards carry their own
// /models/ and /categories/ links. Reading those document-wide would attribute
// other scenes' casts to this one.
func TestToSceneExcludesRelatedRail(t *testing.T) {
	detail := `<html><head><meta property="og:title" content="The Scene" /></head><body>
<h1 class="tracking-tight">THE SCENE</h1><span>Jan 8, 2021</span>
<div class="grid grid-cols-[100px_1fr]"><span class="font-semibold">Models:</span><div>
  <a href="/models/1/real-performer"><div class="chip"><span>Real Performer</span></div></a>
</div></div>
<div class="related-rail">
  <a class="text-default-600" href="/models/2/other-performer"><h3>Other Performer</h3></a>
  <a class="text-default-600" href="/categories/other-category"><h3>Other</h3></a>
</div></body></html>`

	s, srv := newDetailScraper(t, []byte(detail))
	sc, err := s.toScene(context.Background(), "x", sceneRef{id: "9", url: srv.URL + "/scenes/9/x"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(sc.Performers, "Other Performer") {
		t.Errorf("Performers = %v; the related rail leaked in", sc.Performers)
	}
	if !slices.Equal(sc.Performers, []string{"Real Performer"}) {
		t.Errorf("Performers = %v, want [Real Performer]", sc.Performers)
	}
}

// A page with no og:title is not a scene.
func TestToSceneDropsUntitledPage(t *testing.T) {
	s, srv := newDetailScraper(t, []byte(`<html><body>nothing</body></html>`))
	if _, err := s.toScene(context.Background(), "x", sceneRef{id: "1", url: srv.URL + "/scenes/1/x"}, time.Now()); scraper.Classify(err) != scraper.FailureParse {
		t.Errorf("a page with no og:title gave %v, want a parse failure", err)
	}
}

func TestTitleCaseSlug(t *testing.T) {
	cases := map[string]string{
		"guilhermina-johansen": "Guilhermina Johansen",
		"shemale-latina":       "Shemale Latina",
		"solo":                 "Solo",
		"":                     "",
	}
	for in, want := range cases {
		if got := titleCaseSlug(in); got != want {
			t.Errorf("titleCaseSlug(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- end-to-end ----

func TestListScenes(t *testing.T) {
	// The fixtures answer by the sitemap's own live URLs, so no host is
	// rewritten and an unrecorded fetch fails the test instead of leaving it.
	rt := httpx.ReplayFixtures(t, "testdata/replay")

	s := newScraper(siteByID(t, "honeytrans"))
	ch, err := s.ListScenes(context.Background(), "https://honeytrans.com", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)

	if len(scenes) != 3 {
		t.Fatalf("got %d scenes, want 3", len(scenes))
	}
	for _, sc := range scenes {
		if !strings.HasPrefix(sc.URL, "https://honeytrans.com/scenes/") {
			t.Errorf("scene %s has URL %q", sc.ID, sc.URL)
		}
		if sc.Title == "" || sc.Date.IsZero() || len(sc.Performers) == 0 {
			t.Errorf("scene %s incomplete: %+v", sc.ID, sc)
		}
	}
	rt.AssertAllUsed()
}

func TestSitemapErrorIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	s.base = srv.URL

	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	sawErr := false
	for res := range ch {
		if res.Kind == scraper.KindError {
			sawErr = true
		}
	}
	if !sawErr {
		t.Error("a sitemap failure produced no error result")
	}
}

func TestContextCancellation(t *testing.T) {
	sitemap := readFixture(t, "sitemap.xml")
	detail := readFixture(t, "detail.html")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			_, _ = w.Write(sitemap)
			return
		}
		_, _ = w.Write(detail)
	}))
	defer srv.Close()

	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	s.base = srv.URL

	ctx, cancel := context.WithCancel(context.Background())
	ch, err := s.ListScenes(ctx, srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		for range ch {
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("channel did not close after context cancellation")
	}
}

func TestKnownRoundTrip(t *testing.T) {
	detail := readFixture(t, "detail.html")
	var mu sync.Mutex
	hits := map[string]int{}
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/scenes/11/a</loc></url><url><loc>%s/scenes/12/b</loc></url></urlset>`, srv.URL, srv.URL)
			return
		}
		mu.Lock()
		hits[r.URL.Path]++
		mu.Unlock()
		_, _ = w.Write(detail)
	}))
	defer srv.Close()

	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	s.base = srv.URL
	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), srv.URL, o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{})
	// Run 1 fetches both, run 2 none, run 3 the one not known.
	known := "/scenes/" + first[0].ID + "/" + map[string]string{"11": "a", "12": "b"}[first[0].ID]
	if hits[known] != 1 {
		t.Errorf("detail requests for the stored scene = %d, want 1 (run 1 only)", hits[known])
	}
	total := 0
	for _, n := range hits {
		total += n
	}
	if total != 3 {
		t.Errorf("detail requests = %d, want 3", total)
	}
}

// A scene whose own detail page fails, or parses to nothing, has no listing
// title to keep: it is reported on its own and the rest still arrive.
func TestDetailFailureIsReportedAlone(t *testing.T) {
	for _, mode := range []string{"http", "empty"} {
		t.Run(mode, func(t *testing.T) {
			detail := readFixture(t, "detail.html")

			var failed atomic.Bool
			var srv *httptest.Server
			srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sitemap.xml" {
					_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/scenes/11/a</loc></url><url><loc>%s/scenes/12/b</loc></url></urlset>`, srv.URL, srv.URL)
					return
				}
				if mode == "http" && failed.CompareAndSwap(false, true) {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				if mode == "empty" && failed.CompareAndSwap(false, true) {
					_, _ = w.Write([]byte("<html></html>"))
					return
				}
				_, _ = w.Write(detail)
			}))
			defer srv.Close()
			s := newScraper(siteByID(t, "honeytrans"))
			s.Client = srv.Client()
			s.base = srv.URL

			ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
			if err != nil {
				t.Fatal(err)
			}
			scenes, errs := 0, 0
			for res := range ch {
				switch res.Kind {
				case scraper.KindScene:
					scenes++
					if res.Scene.DetailMissing {
						t.Errorf("scene %s marked DetailMissing, want an error alone", res.Scene.ID)
					}
				case scraper.KindError:
					errs++
					if mode == "empty" && scraper.Classify(res.Err) != scraper.FailureParse {
						t.Errorf("error %v is not a parse failure", res.Err)
					}
				}
			}
			if errs != 1 || scenes != 1 {
				t.Errorf("got %d scenes and %d errors, want 1 and 1", scenes, errs)
			}
		})
	}
}

func TestUnreadableDateIsReported(t *testing.T) {
	good := readFixture(t, "detail.html")
	bad := strings.Replace(string(good), ">Jan 8, 2021<", ">Zzz 8, 2021<", 1)
	if bad == string(good) {
		t.Fatal("fixture date not found")
	}
	var first atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			_, _ = fmt.Fprintf(w, `<urlset><url><loc>%s/scenes/11/a</loc></url><url><loc>%s/scenes/12/b</loc></url></urlset>`, srv.URL, srv.URL)
			return
		}
		if first.CompareAndSwap(false, true) {
			_, _ = w.Write([]byte(bad))
			return
		}
		_, _ = w.Write(good)
	}))
	defer srv.Close()
	s := newScraper(siteByID(t, "honeytrans"))
	s.Client = srv.Client()
	s.base = srv.URL

	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}
	scenes, undated, errs := 0, 0, 0
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			scenes++
			if res.Scene.Date.IsZero() {
				undated++
			}
			if res.Scene.DetailMissing {
				t.Errorf("scene %s marked DetailMissing", res.Scene.ID)
			}
		case scraper.KindError:
			errs++
			if scraper.Classify(res.Err) != scraper.FailureParse {
				t.Errorf("error %v is not a parse failure", res.Err)
			}
		}
	}
	if scenes != 2 || undated != 1 || errs != 1 {
		t.Errorf("scenes=%d undated=%d errors=%d, want 2, 1, 1", scenes, undated, errs)
	}
}
