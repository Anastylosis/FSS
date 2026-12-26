package cumperfection

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

// fixture mirrors the real cumperfection.com listing card structure.
const listingFixture = `
<div class="update_block">
<div class="update_details" data-setid="791">
	<!-- Update Thumbnail -->
	<a title="" href="/join/">
		<img id="set-target-791" class="update_thumb thumbs stdimage" src="/content//contentthumbs/11/22/11122-1x.jpg" data-src0_1x="/content//contentthumbs/11/22/11122-1x.jpg" />
	</a>
	<!-- Title -->
	<a title="" href="/join/">
	Pineapple Shock	</a>
	<br />
	<span class="update_models">
	<a href="https://www.cumperfection.com/models/Pina-Wiley.html">Pina Wiley</a>
	</span>
	<div class="update_counts">
		14&nbsp;minute(s)&nbsp;of video
	</div>
	<div class="cell update_date">
		<!-- Date -->
	June 25, 2026
	</div>
</div>
<div class="update_details" data-setid="790">
	<a title="" href="/join/">
		<img id="set-target-790" class="update_thumb thumbs stdimage" data-src0_1x="/content//contentthumbs/11/20/11120-1x.jpg" />
	</a>
	<!-- Title -->
	<a title="" href="/join/">
	Double Trouble	</a>
	<br />
	<span class="update_models">
	<a href="/models/Jane-Doe.html">Jane Doe</a>
	<a href="/models/Mary-Sue.html">Mary Sue</a>
	</span>
	<div class="update_counts">
		22&nbsp;minute(s)&nbsp;of video
	</div>
	<div class="cell update_date">
		<!-- Date -->
	May 1, 2026
	</div>
</div>
</div>
<div class="pagination">Page 1 of 23</div>
`

func TestParseListing(t *testing.T) {
	scenes := parseListing([]byte(listingFixture), "https://www.cumperfection.com/categories/movies.html")
	if len(scenes) != 2 {
		t.Fatalf("expected 2 scenes, got %d", len(scenes))
	}

	s0 := scenes[0]
	if s0.ID != "791" {
		t.Errorf("ID = %q, want 791", s0.ID)
	}
	if s0.Title != "Pineapple Shock" {
		t.Errorf("Title = %q, want Pineapple Shock", s0.Title)
	}
	if len(s0.Performers) != 1 || s0.Performers[0] != "Pina Wiley" {
		t.Errorf("Performers = %v, want [Pina Wiley]", s0.Performers)
	}
	if s0.URL != "https://www.cumperfection.com/models/Pina-Wiley.html" {
		t.Errorf("URL = %q, want featured model page", s0.URL)
	}
	if s0.Duration != 14*60 {
		t.Errorf("Duration = %d, want %d", s0.Duration, 14*60)
	}
	if s0.Date.IsZero() || s0.Date.Format("2006-01-02") != "2026-06-25" {
		t.Errorf("Date = %v, want 2026-06-25", s0.Date)
	}
	if s0.Thumbnail != "https://www.cumperfection.com/content//contentthumbs/11/22/11122-1x.jpg" {
		t.Errorf("Thumbnail = %q", s0.Thumbnail)
	}
	if s0.SiteID != siteID || s0.Studio != studioName {
		t.Errorf("SiteID/Studio = %q/%q", s0.SiteID, s0.Studio)
	}

	s1 := scenes[1]
	if len(s1.Performers) != 2 {
		t.Errorf("expected 2 performers, got %v", s1.Performers)
	}
	if s1.URL != "https://www.cumperfection.com/models/Jane-Doe.html" {
		t.Errorf("URL = %q, want first model page (relative resolved)", s1.URL)
	}
}

func TestEstimateTotal(t *testing.T) {
	if got := estimateTotal([]byte("Page 1 of 23")); got != 23*perPage {
		t.Errorf("estimateTotal = %d, want %d", got, 23*perPage)
	}
	if got := estimateTotal([]byte("no pager")); got != 0 {
		t.Errorf("estimateTotal = %d, want 0", got)
	}
}

func TestMatchesURL(t *testing.T) {
	s := New()
	cases := map[string]bool{
		"https://www.cumperfection.com/":                       true,
		"https://cumperfection.com/categories/movies.html":     true,
		"https://www.cumperfection.com/models/Pina-Wiley.html": true,
		"https://example.com/cumperfection":                    false,
	}
	for u, want := range cases {
		if got := s.MatchesURL(u); got != want {
			t.Errorf("MatchesURL(%q) = %v, want %v", u, got, want)
		}
	}
}

type redirectTransport struct{ target *url.URL }

func (rt redirectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host = rt.target.Scheme, rt.target.Host
	return http.DefaultTransport.RoundTrip(r)
}

func cards(prefix, n int) string {
	var sb strings.Builder
	for i := range n {
		fmt.Fprintf(&sb, `<div class="update_details" data-setid="%d%02d"><!-- Title -->
<a title="" href="/join/">Scene %d%02d</a>
<div class="cell update_date"><!-- Date -->June 25, 2026</div></div>`, prefix, i, prefix, i)
	}
	return sb.String()
}

// A stored card must be skipped on the model page and the paginated walk,
// with KnownScenes alone and StoppedEarly sent once.
func TestKnownScenesRoundTrip(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, cards(1, perPage))
		case "/categories/movies_2_d.html":
			_, _ = fmt.Fprint(w, cards(2, 2))
		case "/models/x.html":
			_, _ = fmt.Fprint(w, cards(3, 3))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)

	for _, studioURL := range []string{siteBase + "/", ts.URL + "/models/x.html"} {
		s := &Scraper{client: &http.Client{Transport: redirectTransport{u}}}
		testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
			return s.ListScenes(context.Background(), studioURL, o)
		}, scraper.ListOpts{})
	}
}

// A full page whose cards are partly untitled must not read as the last page.
func TestUntitledCardDoesNotEndTheWalk(t *testing.T) {
	var page2 atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, strings.Replace(cards(1, perPage), "Scene 100", "", 1))
		case "/categories/movies_2_d.html":
			page2.Add(1)
			_, _ = fmt.Fprint(w, cards(2, 2))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()
	u, _ := url.Parse(ts.URL)
	s := &Scraper{client: &http.Client{Transport: redirectTransport{u}}}
	ch, err := s.ListScenes(context.Background(), siteBase+"/", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if got := len(testutil.CollectScenes(t, ch)); got != perPage-1+2 {
		t.Errorf("got %d scenes, want %d", got, perPage-1+2)
	}
	if page2.Load() != 1 {
		t.Errorf("page 2 requested %d times, want 1", page2.Load())
	}
}
