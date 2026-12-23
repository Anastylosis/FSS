package tmwutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

const fixtureListing = `<!DOCTYPE html>
<html><head></head><body>
<div class="content-block">
    <div class="list-page-heading d-flex">
        <span class="list-page-heading__count clr-main">42</span>
    </div>
    <div class="thumb-list">
        <a class="thumb thumb-video thumb--loading" href="%s/trailers/First-Test-Scene.html">
            <div class="thumb__image__container d-block" data-thumb-scroller>
                <picture class="thumb__picture thumb__picture--set d-block rounding">
                    <img class="ani-th thumb__image" srcset="content/contentthumbs/10/01/100101-1x.jpg 1x,content/contentthumbs/10/01/100101-2x.jpg 2x" />
                </picture>
            </div>
            <div class="thumb__info">
                <header class="thumb__heading d-flex">
                    <h2 class="thumb__title">
                        <span class="thumb__title-link" href="%s/trailers/First-Test-Scene.html" title="First Test Scene">First Test Scene</span>
                    </h2>
                </header>
                <ul class="thumb__actor-list actor__list d-flex">
                    <li class="actor__element">
                        <span class="actor__name" title="Jane Doe">Jane Doe</span>
                    </li>
                    <li class="actor__element">
                        <span class="actor__name" title="John Smith">John Smith</span>
                    </li>
                </ul>
                <div class="thumb__detail d-flex">
                    <span class="thumb__detail__site-link clr-grey">Test Studio</span>
                    <time class="thumb__detail__datetime clr-grey" datetime="2026-05-01T12:00:00">May 01, 2026</time>
                </div>
            </div>
        </a>
        <a class="thumb thumb-video thumb--loading" href="%s/trailers/Second-Scene-Here.html">
            <div class="thumb__image__container d-block" data-thumb-scroller>
                <picture class="thumb__picture thumb__picture--set d-block rounding">
                    <img class="ani-th thumb__image" srcset="content/contentthumbs/20/02/200202-1x.jpg 1x,content/contentthumbs/20/02/200202-2x.jpg 2x" />
                </picture>
            </div>
            <div class="thumb__info">
                <header class="thumb__heading d-flex">
                    <h2 class="thumb__title">
                        <span class="thumb__title-link" href="%s/trailers/Second-Scene-Here.html" title="Second Scene &amp; More">Second Scene &amp; More</span>
                    </h2>
                </header>
                <ul class="thumb__actor-list actor__list d-flex">
                    <li class="actor__element">
                        <span class="actor__name" title="Alice Wonder">Alice Wonder</span>
                    </li>
                </ul>
                <div class="thumb__detail d-flex">
                    <span class="thumb__detail__site-link clr-grey">Test Studio</span>
                    <time class="thumb__detail__datetime clr-grey" datetime="2026-04-28T10:30:00">April 28, 2026</time>
                </div>
            </div>
        </a>
    </div>
</div>
</body></html>`

const fixtureDetail = `<!DOCTYPE html>
<html><head>
<meta property="og:title" content="First Test Scene - Test Studio">
<meta property="og:description" content="A great test scene description.">
<meta property="video:duration" content="1860">
<meta property="video:tag" content="Hardcore">
<meta property="video:tag" content="Blowjob">
<meta property="video:tag" content="Brunette">
<meta property="video:actor:username" content="Jane Doe">
</head><body>
<div class="player-wrapper">
    <h1 class="video-title" id="video-title">First Test Scene</h1>
    <span class="video-info-time">31 min</span>
    <time class="video-info-date" datetime="2026-05-01T12:00:00">May 01, 2026</time>
</div>
<div class="video-info-actors">
    <a class="video-actor-link actor__link" href="/models/Jane-Doe.html" title="Jane Doe">Jane Doe</a>,
    <a class="video-actor-link actor__link" href="/models/John-Smith.html" title="John Smith">John Smith</a>
</div>
<p class="video-description-text" data-video-desc-text>
    A great test scene description with more detail.
</p>
<div class="video-tags">
    <a class="video-tag-link" data-id="1" href="/categories/hardcore.html">Hardcore</a>
    <a class="video-tag-link" data-id="2" href="/categories/blowjob.html">Blowjob</a>
</div>
</body></html>`

func listingHTML(base string) string {
	return fmt.Sprintf(fixtureListing, base, base, base, base)
}

func newTestScraper(ts *httptest.Server) *Scraper {
	return &Scraper{
		client: ts.Client(),
		base:   ts.URL,
		cfg: SiteConfig{
			SiteID:     "tmw-test-studio",
			Slug:       "teststudio",
			Domain:     "teststudio.com",
			StudioName: "Test Studio",
		},
	}
}

func TestParseListingPage(t *testing.T) {
	base := "https://teststudio.com"
	body := []byte(listingHTML(base))
	items := parseListingPage(body, base)

	if len(items) != 2 {
		t.Fatalf("got %d items, want 2", len(items))
	}

	if items[0].id != "First-Test-Scene" {
		t.Errorf("item[0].id = %q, want %q", items[0].id, "First-Test-Scene")
	}
	if items[0].title != "First Test Scene" {
		t.Errorf("item[0].title = %q, want %q", items[0].title, "First Test Scene")
	}
	if items[0].date.IsZero() {
		t.Error("item[0].date is zero")
	}
	if len(items[0].performers) != 2 {
		t.Errorf("item[0].performers = %v, want 2", items[0].performers)
	} else if items[0].performers[0] != "Jane Doe" {
		t.Errorf("item[0].performers[0] = %q, want %q", items[0].performers[0], "Jane Doe")
	}
	if items[0].thumb != base+"/content/contentthumbs/10/01/100101-2x.jpg" {
		t.Errorf("item[0].thumb = %q", items[0].thumb)
	}

	if items[1].id != "Second-Scene-Here" {
		t.Errorf("item[1].id = %q, want %q", items[1].id, "Second-Scene-Here")
	}
	if items[1].title != "Second Scene & More" {
		t.Errorf("item[1].title = %q, want %q", items[1].title, "Second Scene & More")
	}
	if len(items[1].performers) != 1 {
		t.Errorf("item[1].performers = %v, want 1", items[1].performers)
	}
}

func TestParseTotal(t *testing.T) {
	body := []byte(listingHTML("https://example.com"))
	total := parseTotal(body)
	if total != 42 {
		t.Errorf("total = %d, want 42", total)
	}
}

func TestParseTotalWithComma(t *testing.T) {
	body := []byte(`<span class="list-page-heading__count clr-main">6,786</span>`)
	total := parseTotal(body)
	if total != 6786 {
		t.Errorf("total = %d, want 6786", total)
	}
}

func TestListScenes(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/categories/movies_2_d.html":
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		case "/trailers/First-Test-Scene.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		case "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	studioURL := ts.URL + "/categories/movies.html"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}

	var scenes []scraper.SceneResult
	for r := range ch {
		scenes = append(scenes, r)
	}

	var sceneCount int
	for _, r := range scenes {
		switch r.Kind {
		case scraper.KindScene:
			sceneCount++
			if r.Scene.StudioURL != studioURL {
				t.Errorf("StudioURL = %q, want %q", r.Scene.StudioURL, studioURL)
			}
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if sceneCount != 2 {
		t.Errorf("got %d scenes, want 2", sceneCount)
	}
}

func TestListScenesKnownIDs(t *testing.T) {
	var ts *httptest.Server
	var firstDetailHits atomic.Int32
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/trailers/First-Test-Scene.html":
			firstDetailHits.Add(1)
			_, _ = fmt.Fprint(w, fixtureDetail)
		case "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, err := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{
		KnownIDs: map[string]bool{"First-Test-Scene": true},
	})
	if err != nil {
		t.Fatal(err)
	}

	var gotStoppedEarly bool
	var ids []string
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids = append(ids, r.Scene.ID)
		case scraper.KindStoppedEarly:
			gotStoppedEarly = true
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if !gotStoppedEarly {
		t.Error("expected StoppedEarly")
	}
	if len(ids) != 1 || ids[0] != "Second-Scene-Here" {
		t.Errorf("scenes = %v, want the rest of the page after the known one", ids)
	}
	if n := firstDetailHits.Load(); n != 0 {
		t.Errorf("known scene's detail fetched %d times, want 0", n)
	}
}

func TestListScenesKnownScenesKeyedBySiteID(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, err := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{
		KnownScenes: map[scraper.SceneKey]bool{{SiteID: "tmw-test-studio", ID: "First-Test-Scene"}: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	var scenes int
	for r := range ch {
		if r.Kind == scraper.KindScene {
			scenes++
		}
	}
	if scenes != 1 {
		t.Errorf("got %d scenes, want 1", scenes)
	}
}

func TestListScenesKeepsSceneWhenDetailFails(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/categories/movies_2_d.html":
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		case "/trailers/First-Test-Scene.html":
			http.Error(w, "boom", http.StatusNotFound)
		case "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		}
	}))
	defer ts.Close()

	ch, err := newTestScraper(ts).ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]scraper.SceneResult{}
	for r := range ch {
		if r.Kind == scraper.KindScene {
			got[r.Scene.ID] = r
		}
	}
	first, ok := got["First-Test-Scene"]
	if !ok {
		t.Fatalf("scene with a failed detail was dropped; got %v", got)
	}
	if first.Err == nil || !first.Scene.DetailMissing {
		t.Errorf("want detailMissing and an error, got missing=%v err=%v", first.Scene.DetailMissing, first.Err)
	}
	if first.Scene.Title != "First Test Scene" || len(first.Scene.Performers) != 2 {
		t.Errorf("listing fields lost: %+v", first.Scene)
	}
	if second := got["Second-Scene-Here"]; second.Err != nil || second.Scene.DetailMissing {
		t.Errorf("healthy scene marked: %+v", second)
	}
}

const fixturePhotoOnlyListing = `<html><body><div class="thumb-list">
<a class="thumb thumb-photo" href="%s/galleries/Some-Set.html"><span class="thumb__title-link" title="Set">Set</span></a>
</div></body></html>`

func TestListScenesContinuesPastPageOfOnlyPhotoSets(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprintf(w, fixturePhotoOnlyListing, ts.URL)
		case "/categories/movies_2_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/categories/movies_3_d.html":
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		case "/trailers/First-Test-Scene.html", "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	ch, err := newTestScraper(ts).ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if scenes != 2 {
		t.Errorf("got %d scenes, want 2", scenes)
	}
}

func TestListScenesReportsFailedListingPage(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/trailers/First-Test-Scene.html", "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	ch, err := newTestScraper(ts).ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes, errs int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			errs++
		}
	}
	if scenes != 2 || errs != 1 {
		t.Errorf("scenes=%d errors=%d, want 2 and 1", scenes, errs)
	}
}

func TestDetailParsing(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/movies_1_d.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/categories/movies_2_d.html":
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		case "/trailers/First-Test-Scene.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		case "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	ch, err := s.ListScenes(context.Background(), ts.URL+"/categories/movies.html", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}

	for r := range ch {
		if r.Kind != scraper.KindScene {
			continue
		}
		sc := r.Scene

		if sc.Title != "First Test Scene" && sc.Title != "Second Scene & More" {
			t.Errorf("unexpected title = %q", sc.Title)
		}
		if sc.Title == "First Test Scene" {
			if len(sc.Performers) != 2 {
				t.Errorf("performers = %v, want 2", sc.Performers)
			} else if sc.Performers[0] != "Jane Doe" {
				t.Errorf("performers[0] = %q, want %q", sc.Performers[0], "Jane Doe")
			}
		}
		if len(sc.Tags) != 3 {
			t.Errorf("tags = %v, want 3", sc.Tags)
		}
		if sc.Description != "A great test scene description with more detail." {
			t.Errorf("description = %q", sc.Description)
		}
		if sc.Duration != 1860 {
			t.Errorf("duration = %d, want 1860", sc.Duration)
		}
		if sc.Date.IsZero() {
			t.Error("date is zero")
		}
		break
	}
}

const fixtureHubListing = `<!DOCTYPE html>
<html><head></head><body>
<div class="content-block">
    <div class="list-page-heading d-flex">
        <span class="list-page-heading__count clr-main">18</span>
    </div>
    <div class="thumb-list">
        <a class="thumb thumb-photo thumb--loading" href="%s/trailers/Hub-Scene-One.html">
            <div class="thumb__image__container d-block" data-thumb-scroller>
                <picture class="thumb__picture thumb__picture--set d-block rounding">
                    <img class="ani-th thumb__image" srcset="content/contentthumbs/30/03/300303-1x.jpg 1x,content/contentthumbs/30/03/300303-2x.jpg 2x" />
                </picture>
            </div>
            <div class="thumb__info">
                <header class="thumb__heading d-flex">
                    <h2 class="thumb__title">
                        <span class="thumb__title-link" href="%s/trailers/Hub-Scene-One.html" title="Hub Scene One">Hub Scene One</span>
                    </h2>
                </header>
                <ul class="thumb__actor-list actor__list d-flex">
                    <li class="actor__element">
                        <span class="actor__name" title="Hub Actor">Hub Actor</span>
                    </li>
                </ul>
                <div class="thumb__detail d-flex">
                    <span class="thumb__detail__site-link clr-grey">Hub Studio</span>
                    <time class="thumb__detail__datetime clr-grey" datetime="2026-04-15T08:00:00">April 15, 2026</time>
                </div>
            </div>
        </a>
    </div>
</div>
</body></html>`

func hubListingHTML(base string) string {
	return fmt.Sprintf(fixtureHubListing, base, base)
}

func TestListScenesHub(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/categories/hubstudio_1_d.html":
			_, _ = fmt.Fprint(w, hubListingHTML(ts.URL))
		case "/categories/hubstudio_2_d.html":
			_, _ = fmt.Fprint(w, `<html><body></body></html>`)
		case "/trailers/Hub-Scene-One.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := &Scraper{
		client: ts.Client(),
		base:   ts.URL,
		cfg: SiteConfig{
			SiteID:     "tmw-hubstudio",
			Slug:       "hubstudio",
			Domain:     "hubstudio.com",
			StudioName: "Hub Studio",
			Hub:        true,
		},
	}
	studioURL := ts.URL + "/categories/hubstudio_1_d.html"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}

	var sceneCount int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			sceneCount++
			if r.Scene.StudioURL != studioURL {
				t.Errorf("StudioURL = %q, want %q", r.Scene.StudioURL, studioURL)
			}
			if r.Scene.ID != "Hub-Scene-One" {
				t.Errorf("scene ID = %q, want Hub-Scene-One", r.Scene.ID)
			}
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if sceneCount != 1 {
		t.Errorf("got %d scenes, want 1", sceneCount)
	}
}

func TestModelPage(t *testing.T) {
	var ts *httptest.Server
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/models/Jane-Doe.html":
			_, _ = fmt.Fprint(w, listingHTML(ts.URL))
		case "/trailers/First-Test-Scene.html", "/trailers/Second-Scene-Here.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := newTestScraper(ts)
	studioURL := ts.URL + "/models/Jane-Doe.html"
	ch, err := s.ListScenes(context.Background(), studioURL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}

	var sceneCount int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			sceneCount++
			if r.Scene.StudioURL != studioURL {
				t.Errorf("StudioURL = %q, want %q", r.Scene.StudioURL, studioURL)
			}
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if sceneCount != 2 {
		t.Errorf("got %d scenes, want 2", sceneCount)
	}
}

func TestMatchesURL(t *testing.T) {
	s := New(SiteConfig{
		SiteID:     "tmw-anal-angels",
		Slug:       "anal-angels",
		Domain:     "anal-angels.com",
		StudioName: "Anal Angels",
	})

	tests := []struct {
		url  string
		want bool
	}{
		{"https://anal-angels.com/categories/movies.html", true},
		{"https://anal-angels.com/trailers/Some-Scene.html", true},
		{"https://www.anal-angels.com/categories/movies.html", true},
		{"https://teenmegaworld.net/categories/anal-angels_1_d.html", true},
		{"https://teenmegaworld.net/sites/anal-angels", true},
		{"https://teenmegaworld.net/categories/beauty4k_1_d.html", false},
		{"https://other-site.com/categories/movies.html", false},
	}

	for _, tc := range tests {
		got := s.MatchesURL(tc.url)
		if got != tc.want {
			t.Errorf("MatchesURL(%q) = %v, want %v", tc.url, got, tc.want)
		}
	}
}

func TestListScenesStopsWhenPagesRepeat(t *testing.T) {
	var ts *httptest.Server
	var listingHits atomic.Int32
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/categories/hubstudio_"):
			if listingHits.Add(1) > 20 {
				http.Error(w, "runaway walk", http.StatusInternalServerError)
				return
			}
			_, _ = fmt.Fprint(w, hubListingHTML(ts.URL))
		case r.URL.Path == "/trailers/Hub-Scene-One.html":
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := &Scraper{
		client: ts.Client(),
		base:   ts.URL,
		cfg:    SiteConfig{SiteID: "tmw-hubstudio", Slug: "hubstudio", Domain: "hubstudio.com", StudioName: "Hub Studio", Hub: true},
	}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/categories/hubstudio_1_d.html", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var scenes int
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes++
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if scenes != 1 {
		t.Errorf("got %d scenes, want 1", scenes)
	}
	if n := listingHits.Load(); n != 2 {
		t.Errorf("listing requests = %d, want 2", n)
	}
}

// A hub clamps past the last page, so the walk must end on the stated total
// rather than on the repeat guard.
func TestListScenesEndsOnTotalWithoutRepeatingPage(t *testing.T) {
	const pages = 3
	var ts *httptest.Server
	var listingHits atomic.Int32
	card := func(n int) string {
		return fmt.Sprintf(`<a class="thumb thumb-video" href="%s/trailers/Scene-%d.html"><span class="thumb__title-link" title="Scene %d">x</span></a>`, ts.URL, n, n)
	}
	ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/categories/hubstudio_"):
			var page int
			if _, err := fmt.Sscanf(r.URL.Path, "/categories/hubstudio_%d_d.html", &page); err != nil {
				http.NotFound(w, r)
				return
			}
			if listingHits.Add(1) > 20 {
				http.Error(w, "runaway walk", http.StatusInternalServerError)
				return
			}
			page = min(page, pages)
			_, _ = fmt.Fprintf(w, `<span class="list-page-heading__count clr-main">%d</span>%s%s`, pages*2, card(page*2-1), card(page*2))
		case strings.HasPrefix(r.URL.Path, "/trailers/"):
			_, _ = fmt.Fprint(w, fixtureDetail)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	s := &Scraper{
		client: ts.Client(),
		base:   ts.URL,
		cfg:    SiteConfig{SiteID: "tmw-hubstudio", Slug: "hubstudio", Domain: "hubstudio.com", StudioName: "Hub Studio", Hub: true},
	}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/categories/hubstudio_1_d.html", scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int{}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			ids[r.Scene.ID]++
		case scraper.KindError:
			t.Errorf("unexpected error: %v", r.Err)
		}
	}
	if len(ids) != pages*2 {
		t.Errorf("got %d distinct scenes, want %d", len(ids), pages*2)
	}
	for id, n := range ids {
		if n != 1 {
			t.Errorf("scene %s emitted %d times", id, n)
		}
	}
	// The repeat guard needs a request past the last page, which would also
	// print its warning; the warn writer is unexported, so count requests.
	if n := listingHits.Load(); n != pages {
		t.Errorf("listing requests = %d, want %d", n, pages)
	}
}

func TestFilteredURLRequestsADifferentFirstPage(t *testing.T) {
	cases := []struct {
		name, path, wantFirst string
	}{
		{"main listing", "/categories/movies.html", "/categories/movies_1_d.html"},
		{"model page", "/models/Jane-Doe.html", "/models/Jane-Doe.html"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var mu sync.Mutex
			first := ""
			var ts *httptest.Server
			ts = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				if first == "" {
					first = r.URL.Path
				}
				mu.Unlock()
				switch {
				case strings.HasPrefix(r.URL.Path, "/trailers/"):
					_, _ = fmt.Fprint(w, fixtureDetail)
				case r.URL.Path == "/categories/movies_1_d.html" || r.URL.Path == "/models/Jane-Doe.html":
					_, _ = fmt.Fprint(w, listingHTML(ts.URL))
				default:
					_, _ = fmt.Fprint(w, `<html><body></body></html>`)
				}
			}))
			defer ts.Close()
			s := newTestScraper(ts)
			ch, err := s.ListScenes(context.Background(), ts.URL+c.path, scraper.ListOpts{})
			if err != nil {
				t.Fatal(err)
			}
			scenes := 0
			for r := range ch {
				if r.Kind == scraper.KindScene {
					scenes++
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if first != c.wantFirst {
				t.Errorf("first request = %q, want %q", first, c.wantFirst)
			}
			if scenes != 2 {
				t.Errorf("scenes = %d, want 2", scenes)
			}
		})
	}
}

func TestPatternsDoNotAdvertiseScenePages(t *testing.T) {
	s := New(SiteConfig{SiteID: "tmw-x", Slug: "x", Domain: "x.com", StudioName: "X"})
	for _, p := range s.Patterns() {
		if strings.Contains(p, "/trailers/") {
			t.Errorf("pattern %q advertises a scene page", p)
		}
	}
}
