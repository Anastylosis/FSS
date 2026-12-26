package alternadudes

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

var _ scraper.StudioScraper = (*Scraper)(nil)

const testCard = `<div class="item col-lg-4 col-md-4 col-12 padx">
  <div class="product-item">
    <div class="pi-img-wrapper">
      <a href="https://www.alternadudes.com/trailers/Test-Scene.html"
         onclick="tload('/trailers/test-trailer.mp4'); return false;">
        <img src="/content/contentthumbs/54/56/15456-1x.jpg" alt="Test Scene" class="img-fluid">
      </a>
    </div>
  </div>
</div>`

const testCardNoTrailer = `<div class="item col-lg-4 col-md-4 col-12 padx">
  <div class="product-item">
    <div class="pi-img-wrapper">
      <a href="https://secure.alternadudes.com/signup/signup.php">
        <img src="/content/contentthumbs/12/34/12345-1x.jpg" alt="Old Scene" class="img-fluid">
      </a>
    </div>
  </div>
</div>`

func TestParseListingPage(t *testing.T) {
	body := []byte(testCard + testCardNoTrailer)
	entries := parseListingPage(body, "https://www.alternadudes.com/categories/movies.html")
	if len(entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(entries))
	}

	e := entries[0]
	if e.id != "15456" {
		t.Errorf("id = %q, want 15456", e.id)
	}
	if e.title != "Test Scene" {
		t.Errorf("title = %q, want Test Scene", e.title)
	}
	if e.thumbnail != "https://www.alternadudes.com/content/contentthumbs/54/56/15456-1x.jpg" {
		t.Errorf("thumbnail = %q", e.thumbnail)
	}
	if e.trailerURL != "/trailers/Test-Scene.html" {
		t.Errorf("trailerURL = %q, want /trailers/Test-Scene.html", e.trailerURL)
	}

	e2 := entries[1]
	if e2.id != "12345" {
		t.Errorf("id = %q, want 12345", e2.id)
	}
	if e2.trailerURL != "" {
		t.Errorf("trailerURL = %q, want empty", e2.trailerURL)
	}
	if e2.listURL != "https://www.alternadudes.com/categories/movies.html" {
		t.Errorf("listURL = %q", e2.listURL)
	}
}

// A card with no trailer anchor still has to carry a URL: the listing page it
// appeared on is the only place the scene is reachable.
func TestProcessEntryWithoutTrailerFallsBackToListingPage(t *testing.T) {
	s := New()
	entry := listEntry{
		id:      "12345",
		title:   "No Trailer",
		listURL: "https://www.alternadudes.com/categories/movies_3_d.html",
	}
	scene, err := s.processEntry(context.Background(), "https://www.alternadudes.com", "https://www.alternadudes.com/", entry)
	if err != nil {
		t.Fatalf("processEntry: %v", err)
	}
	if scene.URL != "https://www.alternadudes.com/categories/movies_3_d.html#12345" {
		t.Errorf("URL = %q", scene.URL)
	}
}

func TestEstimateTotal(t *testing.T) {
	body := []byte(`<a href="movies_2_d.html">2</a><a href="movies_39_d.html">39</a>`)
	if got := estimateTotal(body, 12); got != 468 {
		t.Errorf("estimateTotal = %d, want 468", got)
	}
}

func TestPageURL(t *testing.T) {
	base := "https://www.alternadudes.com"
	if got := pageURL(base, 1); got != "https://www.alternadudes.com/categories/movies.html" {
		t.Errorf("page 1 = %q", got)
	}
	if got := pageURL(base, 5); got != "https://www.alternadudes.com/categories/movies_5_d.html" {
		t.Errorf("page 5 = %q", got)
	}
}

const detailPage = `<html><head>
<meta name="keywords" content="Balls,Blonde,Dirty Talk,Thick Cock,Christop">
<meta property="og:image" content="https://www.alternadudes.com/content/test/0.jpg">
</head><body>
<h4>A great scene description here.</h4>
</body></html>`

var testPageNumRe = regexp.MustCompile(`movies_(\d+)_d\.html`)

func newTestServer(pages [][]string, detail string) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")

		switch r.URL.Path {
		case "/trailers/Test-Scene.html":
			_, _ = fmt.Fprint(w, detail)

		default:
			pageNum := 1
			if m := testPageNumRe.FindStringSubmatch(r.URL.Path); m != nil {
				pageNum, _ = strconv.Atoi(m[1])
			}
			idx := pageNum - 1
			if idx >= 0 && idx < len(pages) {
				pager := ""
				for p := 2; p <= len(pages); p++ {
					pager += fmt.Sprintf(`<a href="movies_%d_d.html">%d</a>`, p, p)
				}
				var cards string
				for _, id := range pages[idx] {
					cards += fmt.Sprintf(`<div class="item col-lg-4 col-md-4 col-12 padx">
  <div class="product-item">
    <div class="pi-img-wrapper">
      <a href="/trailers/Test-Scene.html">
        <img src="/content/contentthumbs/00/00/%s-1x.jpg" alt="Scene %s" class="img-fluid">
      </a>
    </div>
  </div>
</div>`, id, id)
				}
				_, _ = fmt.Fprint(w, pager+cards)
			}
		}
	}))
}

func TestRun(t *testing.T) {
	ts := newTestServer([][]string{{"100", "200"}}, detailPage)
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{
		Workers: 1,
		Delay:   time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	got := testutil.CollectScenes(t, ch)
	if len(got) != 2 {
		t.Fatalf("got %d scenes, want 2", len(got))
	}
	if got[0].SiteID != "alternadudes" {
		t.Errorf("siteID = %q", got[0].SiteID)
	}
}

func TestKnownIDs(t *testing.T) {
	ts := newTestServer([][]string{{"1", "2", "3"}}, detailPage)
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{
		Workers:  1,
		KnownIDs: map[string]bool{"2": true},
		Delay:    time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	got, stopped := testutil.CollectScenesWithStop(t, ch)
	if len(got) != 2 {
		t.Fatalf("got %d scenes, want 2 (the page is finished past the known card)", len(got))
	}
	if !stopped {
		t.Error("expected StoppedEarly")
	}
}

func TestModelPage(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/models/SomeModel.html":
			cards := ""
			for _, id := range []string{"500", "600"} {
				cards += fmt.Sprintf(`<div class="item col-lg-4 col-md-4 col-12 padx">
  <div class="product-item">
    <div class="pi-img-wrapper">
      <a href="/trailers/Test-Scene.html">
        <img src="/content/contentthumbs/00/00/%s-1x.jpg" alt="Scene %s" class="img-fluid">
      </a>
    </div>
  </div>
</div>`, id, id)
			}
			_, _ = fmt.Fprint(w, cards)
		case "/trailers/Test-Scene.html":
			_, _ = fmt.Fprint(w, detailPage)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	modelURL := ts.URL + "/models/SomeModel.html"
	ch, err := s.ListScenes(context.Background(), modelURL, scraper.ListOpts{
		Workers: 1,
		Delay:   time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	got := testutil.CollectScenes(t, ch)
	if len(got) != 2 {
		t.Fatalf("got %d scenes, want 2", len(got))
	}
	for _, sc := range got {
		if sc.StudioURL != modelURL {
			t.Errorf("StudioURL = %q, want %q", sc.StudioURL, modelURL)
		}
	}
}

func TestPagination(t *testing.T) {
	ts := newTestServer([][]string{{"10", "20"}, {"30"}}, detailPage)
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{
		Workers: 1,
		Delay:   time.Millisecond,
	})
	if err != nil {
		t.Fatal(err)
	}

	got := testutil.CollectScenes(t, ch)
	if len(got) != 3 {
		t.Fatalf("got %d scenes, want 3", len(got))
	}
}

// roundTripServer serves a listing of two pages and a model page whose cards
// each link to their own trailer page, and counts trailer requests per path.
func roundTripServer(mu *sync.Mutex, trailerHits map[string]int) *httptest.Server {
	card := func(id string) string {
		return fmt.Sprintf(`<div class="item col-lg-4 col-md-4 col-12 padx"><div class="product-item"><div class="pi-img-wrapper">
<a href="/trailers/T-%s.html"><img src="/content/contentthumbs/00/00/%s-1x.jpg" alt="Scene %s" class="img-fluid"></a></div></div></div>`, id, id, id)
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch {
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			mu.Lock()
			trailerHits[r.URL.Path]++
			mu.Unlock()
			_, _ = fmt.Fprint(w, detailPage)
		case r.URL.Path == "/models/M.html":
			_, _ = fmt.Fprint(w, card("1")+card("2"))
		case strings.Contains(r.URL.Path, "movies_2_d"):
			_, _ = fmt.Fprint(w, `<a href="movies_2_d.html">2</a>`+card("3"))
		case strings.Contains(r.URL.Path, "movies_"):
		default:
			_, _ = fmt.Fprint(w, `<a href="movies_2_d.html">2</a>`+card("1")+card("2"))
		}
	}))
}

func TestKnownRoundTrip(t *testing.T) {
	for name, path := range map[string]string{"listing": "", "model": "/models/M.html"} {
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			hits := map[string]int{}
			ts := roundTripServer(&mu, hits)
			defer ts.Close()

			s := &Scraper{client: ts.Client(), base: ts.URL}
			var runs int
			first := testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
				mu.Lock()
				runs++
				if runs == 2 {
					clear(hits)
				}
				mu.Unlock()
				return s.ListScenes(context.Background(), ts.URL+path, o)
			}, scraper.ListOpts{Workers: 1, Delay: time.Millisecond})
			want := 3
			if name == "model" {
				want = 2
			}
			if len(first) != want {
				t.Fatalf("first run emitted %d scenes, want %d", len(first), want)
			}
			mu.Lock()
			defer mu.Unlock()
			// Hits now cover runs 2 and 3: run 2 knew everything, run 3 all but one.
			if len(hits) > want-1 {
				t.Errorf("trailer pages requested after run 1: %v", hits)
			}
			for p, n := range hits {
				if n > 1 {
					t.Errorf("%s requested %d times over the two known runs", p, n)
				}
			}
			if hits["/trailers/T-"+first[0].ID+".html"] != 0 {
				t.Errorf("stored scene %s had its trailer requested", first[0].ID)
			}
		})
	}
}

func TestFailedDetailMarksSceneOnce(t *testing.T) {
	inner := newTestServer([][]string{{"100", "200"}}, detailPage)
	defer inner.Close()
	h := inner.Config.Handler
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/trailers/") {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client(), base: ts.URL}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 1, Delay: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, marked, errs int
	for r := range ch {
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
	if scenes != 2 || marked != 2 || errs != 0 {
		t.Errorf("scenes=%d marked-with-error=%d separate errors=%d, want 2, 2, 0", scenes, marked, errs)
	}
}
