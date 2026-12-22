package japanhdv

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func loadFixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return b
}

func TestMatchesURL(t *testing.T) {
	s := New()
	good := []string{
		"https://japanhdv.com/",
		"https://www.japanhdv.com/japan-porn/page/2/",
		"http://japanhdv.com/wife-for-rent-runa-nanami-scene1/",
	}
	for _, u := range good {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false, want true", u)
		}
	}
	for _, u := range []string{"https://example.com/", "https://notjapanhdv.org/"} {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true, want false", u)
		}
	}
}

func TestParseListing(t *testing.T) {
	items := parseListing(loadFixture(t, "listing.html"))
	if len(items) != 4 {
		t.Fatalf("parseListing returned %d items, want 4", len(items))
	}
	it := items[0]
	if it.id != "cheating-wife-akari-amamiya-scene3" {
		t.Errorf("id = %q", it.id)
	}
	if it.title != "Skinny Wife Akari Amamiya Gives Herself A High Pitched Orgasm" {
		t.Errorf("title = %q", it.title)
	}
	if it.url != "https://japanhdv.com/cheating-wife-akari-amamiya-scene3/" {
		t.Errorf("url = %q", it.url)
	}
	if it.duration != 10*60+34 {
		t.Errorf("duration = %d, want %d", it.duration, 10*60+34)
	}
	if len(it.performers) != 1 || it.performers[0] != "Akari Amamiya" {
		t.Errorf("performers = %v", it.performers)
	}
	if len(it.categories) != 2 || it.categories[0] != "Solo" || it.categories[1] != "Toys" {
		t.Errorf("categories = %v", it.categories)
	}
	if it.thumbnail != "https://static.japanhdv.com/cache/360x200/50/content/videos/Cheating_Wife_Akari_Amamiya/scene3/11.jpg" {
		t.Errorf("thumbnail = %q", it.thumbnail)
	}
	for _, c := range items {
		if c.id == "" || c.title == "" || c.thumbnail == "" || c.duration == 0 || len(c.performers) == 0 {
			t.Errorf("incomplete card: %+v", c)
		}
	}
}

func TestParseListingOldTheme(t *testing.T) {
	old := `<a title="x" href="https://japanhdv.com/a-scene1/" class="video-thumb-prev"><h3 class="title_desc">x</h3></a>`
	if got := parseListing([]byte(old)); len(got) != 0 {
		t.Errorf("old markup parsed as %d cards", len(got))
	}
}

func TestMaxPageNum(t *testing.T) {
	if got := maxPageNum(loadFixture(t, "listing.html")); got != 51 {
		t.Errorf("maxPageNum = %d, want 51", got)
	}
}

func TestParseDetail(t *testing.T) {
	d := parseDetail(loadFixture(t, "detail.html"))
	if !strings.HasPrefix(d.description, "Akari Amamiya had some wild adventures") ||
		!strings.HasSuffix(d.description, "We love married women like Akari Amamiya!") {
		t.Errorf("description = %q", d.description)
	}
	if strings.Contains(d.description, "&#8217;") || !strings.Contains(d.description, "That\u2019s why") {
		t.Errorf("description not unescaped: %q", d.description)
	}
	if len(d.performers) != 1 || d.performers[0] != "Akari Amamiya" {
		t.Errorf("performers = %v", d.performers)
	}
	if d.series != "Cheating Wife" {
		t.Errorf("series = %q", d.series)
	}
	want := []string{"Close Up", "Fingering", "HD", "Shaved Pussy", "Small Tits", "Solo", "Spread pussy", "Toys"}
	if strings.Join(d.categories, "|") != strings.Join(want, "|") {
		t.Errorf("categories = %v", d.categories)
	}
	if d.dateErr != nil || !d.date.Equal(time.Date(2026, 12, 6, 2, 0, 42, 0, time.UTC)) {
		t.Errorf("date = %v, err %v", d.date, d.dateErr)
	}
}

func TestParseDetailBadDate(t *testing.T) {
	d := parseDetail([]byte(`{"uploadDate":"yesterday"}`))
	if d.dateErr == nil || !d.date.IsZero() {
		t.Errorf("date = %v, err %v", d.date, d.dateErr)
	}
}

// site serves the fixtures like the live theme: page 1 at /japan-porn/ (the
// /page/1/ form redirects there), page 2 as the last page, any other path a detail.
type site struct {
	mu       sync.Mutex
	requests []string
	listing1 string
	listing2 string
	detail   []byte
}

func newSite(t *testing.T) *site {
	t.Helper()
	l := string(loadFixture(t, "listing.html"))
	l2 := strings.NewReplacer("-scene", "-b-scene").Replace(l)
	l2 = regexp.MustCompile(`<a class="next page-numbers"[^>]*>[^<]*</a>`).ReplaceAllString(l2, "")
	return &site{listing1: l, listing2: l2, detail: loadFixture(t, "detail.html")}
}

func (st *site) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		st.requests = append(st.requests, r.URL.Path)
		st.mu.Unlock()
		local := func(b string) []byte {
			return []byte(strings.ReplaceAll(b, "https://japanhdv.com", "http://"+r.Host))
		}
		switch r.URL.Path {
		case "/japan-porn/":
			_, _ = w.Write(local(st.listing1))
		case "/japan-porn/page/2/":
			_, _ = w.Write(local(st.listing2))
		case "/japan-porn/page/1/":
			http.Redirect(w, r, "/japan-porn/", http.StatusMovedPermanently)
		default:
			_, _ = w.Write(st.detail)
		}
	})
}

func (st *site) scraper(ts *httptest.Server) *Scraper {
	s := New()
	s.base = ts.URL
	s.client = ts.Client()
	return s
}

func TestRunEndToEnd(t *testing.T) {
	st := newSite(t)
	ts := httptest.NewServer(st.handler())
	defer ts.Close()

	ch, err := st.scraper(ts).ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 2})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}
	var scenes int
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			scenes++
			sc := res.Scene
			if sc.ID == "" || sc.Title == "" || sc.URL == "" {
				t.Errorf("incomplete scene: %+v", sc)
			}
			if sc.SiteID != "japanhdv" || sc.Studio != "Japan HDV" {
				t.Errorf("wrong site/studio: %q / %q", sc.SiteID, sc.Studio)
			}
			if sc.ScrapedAt.IsZero() || sc.Date.IsZero() {
				t.Errorf("scene %s: ScrapedAt %v, Date %v", sc.ID, sc.ScrapedAt, sc.Date)
			}
			if !strings.HasPrefix(sc.Description, "Akari Amamiya had some wild adventures") {
				t.Errorf("scene %s not enriched from detail: %q", sc.ID, sc.Description)
			}
		case scraper.KindError:
			t.Errorf("unexpected error result: %v", res.Err)
		}
	}
	if scenes != 8 {
		t.Errorf("scenes = %d, want 8 (two pages of 4)", scenes)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	got := map[string]bool{}
	for _, p := range st.requests {
		got[p] = true
	}
	if !got["/japan-porn/"] || !got["/japan-porn/page/2/"] || got["/japan-porn/page/1/"] || got["/japan-porn/page/3/"] {
		t.Errorf("listing requests = %v", st.requests)
	}
}

func TestEmptyFirstPageIsParseError(t *testing.T) {
	st := newSite(t)
	st.listing1 = "<html><body>new theme, no cards</body></html>"
	ts := httptest.NewServer(st.handler())
	defer ts.Close()

	ch, err := st.scraper(ts).ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}
	var scenes, errs int
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 0 || errs == 0 {
		t.Errorf("scenes = %d, errors = %d; want an error and no scenes", scenes, errs)
	}
}

func TestKnownIDsEarlyStop(t *testing.T) {
	st := newSite(t)
	ts := httptest.NewServer(st.handler())
	defer ts.Close()

	known := map[string]bool{"cheating-wife-akari-amamiya-scene3": true}
	ch, err := st.scraper(ts).ListScenes(context.Background(), ts.URL+"/", scraper.ListOpts{Workers: 2, KnownIDs: known})
	if err != nil {
		t.Fatalf("ListScenes: %v", err)
	}
	var stopped bool
	scenes := 0
	for res := range ch {
		switch res.Kind {
		case scraper.KindStoppedEarly:
			stopped = true
		case scraper.KindScene:
			scenes++
		}
	}
	if !stopped {
		t.Error("expected StoppedEarly when a card is a known ID")
	}
	if scenes != 3 {
		t.Errorf("scenes = %d, want the other 3 cards of page 1", scenes)
	}
}

func TestKnownRoundTrip(t *testing.T) {
	st := newSite(t)
	ts := httptest.NewServer(st.handler())
	defer ts.Close()

	run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		st.mu.Lock()
		st.requests = nil
		st.mu.Unlock()
		return st.scraper(ts).ListScenes(context.Background(), ts.URL+"/", o)
	}
	first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{Workers: 2})
	// The last run knew first[0]: its detail page must not have been requested.
	st.mu.Lock()
	defer st.mu.Unlock()
	want := strings.TrimPrefix(first[0].URL, ts.URL)
	for _, p := range st.requests {
		if p == want {
			t.Errorf("detail requested for known scene %s: %v", first[0].ID, st.requests)
		}
	}
}
