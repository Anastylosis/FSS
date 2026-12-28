package zishy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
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

func TestID(t *testing.T) {
	if got := New().ID(); got != siteID {
		t.Errorf("ID() = %q, want %q", got, siteID)
	}
}

// The site's former TLS stack offered nothing Go's default cipher list would
// negotiate, so a plain client could not complete the handshake at all.
func TestUsesTheLegacyTLSClient(t *testing.T) {
	got := New().Client.Transport
	if got != httpx.NewLegacyTLSClient(0).Transport {
		t.Errorf("Transport is %T, not the legacy-TLS pool — the default transport cannot reach zishy.com", got)
	}
}

func TestMatchesURL(t *testing.T) {
	s := New()
	cases := map[string]bool{
		"https://www.zishy.com":                    true,
		"https://zishy.com/albums?page=2":          true,
		"https://zishy.com/albums/2718-mirra-jean": true,
		"https://zishy.com.evil.test/":             false,
		"":                                         false,
	}
	for u, want := range cases {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

func TestParseListing(t *testing.T) {
	items := parseListing(readFixture(t, "listing.html"))
	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}

	// Albums up to 2807 keep the number their old links carried.
	it := items[1]
	if it.id != "2807" || it.title != "Jupiter Stassy So Much White" {
		t.Errorf("id/title = %q/%q", it.id, it.title)
	}
	if want := siteBase + "/albums/2807-jupiter-stassy-so-much-white"; it.url != want {
		t.Errorf("url = %q, want %q", it.url, want)
	}
	if want := siteBase + "/photos/166894/preview?size=small"; it.thumb != want {
		t.Errorf("thumb = %q, want %q", it.thumb, want)
	}
	if want := time.Date(2026, time.November, 30, 0, 0, 0, 0, time.UTC); !it.date.Equal(want) {
		t.Errorf("date = %v, want %v", it.date, want)
	}

	// Newer albums have no number in the link.
	it = items[0]
	if it.id != "1000000183" || it.url != siteBase+"/albums/luci-pineda-everyone-needs-water" {
		t.Errorf("id/url = %q/%q", it.id, it.url)
	}
}

func TestNormalizeURL(t *testing.T) {
	cases := map[string]string{
		"albums/1-x":     siteBase + "/albums/1-x",
		"/uploads/a.jpg": siteBase + "/uploads/a.jpg",
		"//cdn/a.jpg":    "https://cdn/a.jpg",
		"https://x/a":    "https://x/a",
	}
	for in, want := range cases {
		if got := normalizeURL(in); got != want {
			t.Errorf("normalizeURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// ---- detail ----

func TestApplyDetail(t *testing.T) {
	var sc models.Scene
	applyDetail(&sc, string(readFixture(t, "detail.html")))

	if sc.Description == "" || strings.Contains(sc.Description, "<") {
		t.Errorf("Description = %q", sc.Description)
	}
	if !slices.Equal(sc.Performers, []string{"Mirra Jean"}) {
		t.Errorf("Performers = %v", sc.Performers)
	}
	if !slices.Equal(sc.Tags, []string{"denim", "hairy", "public"}) {
		t.Errorf("Tags = %v", sc.Tags)
	}
	if want := time.Date(2026, time.June, 20, 0, 0, 0, 0, time.UTC); !sc.Date.Equal(want) {
		t.Errorf("Date = %v, want %v", sc.Date, want)
	}
}

// The card's date wins and the detail is only a fallback.
func TestCardDateWinsOverDetail(t *testing.T) {
	want := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)
	sc := models.Scene{Date: want}
	applyDetail(&sc, string(readFixture(t, "detail.html")))
	if !sc.Date.Equal(want) {
		t.Errorf("Date = %v, want the card's value", sc.Date)
	}
}

func TestDisplayName(t *testing.T) {
	cases := []struct{ name, title, want string }{
		{"mirra jean", "", "Mirra Jean"},
		{"mirra jean", "Mirra Jean In and Out of Jeans", "Mirra Jean"},
		{"anna mcrae", "Meet Anna McRae", "Anna McRae"},
		{"élodie x", "Élodie X at Home", "Élodie X"},
		{"", "Untitled", ""},
	}
	for _, c := range cases {
		if got := displayName(c.name, c.title); got != c.want {
			t.Errorf("displayName(%q, %q) = %q, want %q", c.name, c.title, got, c.want)
		}
	}
}

// ---- end-to-end ----

func newSiteServer(t *testing.T) (*httptest.Server, func() int) {
	t.Helper()
	listing := readFixture(t, "listing.html")
	pastEnd := readFixture(t, "listing_past_end.html")
	detail := readFixture(t, "detail.html")
	var listPages atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/albums/") {
			_, _ = w.Write(detail)
			return
		}
		if listPages.Add(1) == 1 {
			_, _ = w.Write(listing)
			return
		}
		_, _ = w.Write(pastEnd)
	}))
	t.Cleanup(srv.Close)

	orig := siteBase
	siteBase = srv.URL
	t.Cleanup(func() { siteBase = orig })

	return srv, func() int { return int(listPages.Load()) }
}

func TestListScenes(t *testing.T) {
	srv, listPages := newSiteServer(t)
	s := New()
	s.Client = srv.Client()

	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)

	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	for _, sc := range scenes {
		if sc.SiteID != siteID || sc.Studio != studioName {
			t.Errorf("scene %s: SiteID=%q Studio=%q", sc.ID, sc.SiteID, sc.Studio)
		}
		if sc.Title == "" || sc.Date.IsZero() {
			t.Errorf("scene %s incomplete: %+v", sc.ID, sc)
		}
		// Zishy publishes photo albums; there is no video section at all.
		if sc.Duration != 0 {
			t.Errorf("scene %s: Duration = %d, want 0", sc.ID, sc.Duration)
		}
	}
	if got := listPages(); got != 2 {
		t.Errorf("fetched %d listing pages, want 2", got)
	}
}

func TestDetailFailureKeepsTheCard(t *testing.T) {
	listing := readFixture(t, "listing.html")
	pastEnd := readFixture(t, "listing_past_end.html")
	var listPages atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/albums/") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if listPages.Add(1) == 1 {
			_, _ = w.Write(listing)
			return
		}
		_, _ = w.Write(pastEnd)
	}))
	defer srv.Close()

	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	s := New()
	s.Client = srv.Client()

	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 2 {
		t.Fatalf("got %d scenes, want 2", len(scenes))
	}
	if scenes[0].Title == "" || scenes[0].Date.IsZero() {
		t.Errorf("card fields lost on detail failure: %+v", scenes[0])
	}
}

func TestContextCancellation(t *testing.T) {
	srv, _ := newSiteServer(t)
	s := New()
	s.Client = srv.Client()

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

func TestListingErrorIsReported(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	s := New()
	s.Client = srv.Client()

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
		t.Error("a listing failure produced no error result")
	}
}

func TestEmptyFirstPageIsAParseError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(readFixture(t, "listing_past_end.html"))
	}))
	defer srv.Close()

	orig := siteBase
	siteBase = srv.URL
	defer func() { siteBase = orig }()

	s := New()
	s.Client = srv.Client()
	ch, err := s.ListScenes(context.Background(), srv.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var errs []error
	for res := range ch {
		if res.Kind == scraper.KindError {
			errs = append(errs, res.Err)
		}
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}
