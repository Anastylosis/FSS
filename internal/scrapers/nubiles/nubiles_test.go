package nubiles

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/internal/httpx"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func TestMatchesURL(t *testing.T) {
	s := New()
	cases := []struct {
		url  string
		want bool
	}{
		{"https://nubiles-porn.com", true},
		{"https://www.nubiles-porn.com", true},
		{"https://nubiles-porn.com/model/profile/4854/cherie-deville", true},
		{"https://nubiles-porn.com/video/category/3/milf", true},
		{"https://nubiles.net", true},
		{"https://momsteachsex.com", true},
		{"https://stepsiblingscaught.com", true},
		{"https://myfamilypies.com", true},
		{"https://princesscum.com", true},
		{"https://badteenspunished.com", true},
		{"https://nubileset.com", true},
		{"https://petitehdporn.com", true},
		{"https://cumswappingsis.com", true},
		{"https://familyswap.xxx", true},
		{"https://caughtmycoach.com", true},
		{"https://detentiongirls.com", true},
		{"https://realitysis.com", true},
		{"https://shesbreedingmaterial.com", true},
		{"https://youngermommy.com", true},
		{"https://petiteballerinasfucked.com", true},
		{"https://nubiles-casting.com", true},
		{"https://deeplush.com", true},
		{"https://www.glowingdesire.com", true},
		{"https://thepovgod.com", true},
		{"https://cheatingmommy.com", true},
		{"https://doublepies.com", true},
		{"https://milfcoach.com", true},
		{"https://www.brazzers.com", false},
		{"https://example.com", false},
	}
	for _, c := range cases {
		if got := s.MatchesURL(c.url); got != c.want {
			t.Errorf("MatchesURL(%q) = %v, want %v", c.url, got, c.want)
		}
	}
}

func TestParseFilter(t *testing.T) {
	cases := []struct {
		url      string
		wantMode filterMode
		wantID   string
	}{
		{"https://nubiles-porn.com", filterAll, ""},
		{"https://momsteachsex.com", filterAll, ""},
		{"https://nubiles-porn.com/model/profile/4854/cherie-deville", filterModel, "4854"},
		{"https://nubiles-porn.com/video/category/3/milf", filterCategory, "3"},
	}
	for _, c := range cases {
		f := parseFilter(c.url)
		if f.mode != c.wantMode {
			t.Errorf("parseFilter(%q).mode = %d, want %d", c.url, f.mode, c.wantMode)
		}
		if f.id != c.wantID {
			t.Errorf("parseFilter(%q).id = %q, want %q", c.url, f.id, c.wantID)
		}
	}
}

func TestListingURL(t *testing.T) {
	base := "https://nubiles-porn.com"
	cases := []struct {
		f      filter
		offset int
		want   string
	}{
		{filter{mode: filterAll}, 0, "https://nubiles-porn.com/video/gallery"},
		{filter{mode: filterAll}, 12, "https://nubiles-porn.com/video/gallery/12"},
		{filter{mode: filterCategory, id: "3", slug: "milf"}, 0, "https://nubiles-porn.com/video/category/3/milf"},
		{filter{mode: filterCategory, id: "3", slug: "milf"}, 24, "https://nubiles-porn.com/video/category/3/milf/24"},
	}
	for _, c := range cases {
		got := listingURL(base, c.f, c.offset)
		if got != c.want {
			t.Errorf("listingURL(%v, %d) = %q, want %q", c.f, c.offset, got, c.want)
		}
	}
}

func TestModelProfileURL(t *testing.T) {
	f := filter{mode: filterModel, id: "4854", slug: "cherie-deville"}
	got := modelProfileURL("https://nubiles-porn.com", f)
	want := "https://nubiles-porn.com/model/profile/4854/cherie-deville"
	if got != want {
		t.Errorf("modelProfileURL = %q, want %q", got, want)
	}
}

func TestBestSrcset(t *testing.T) {
	srcset := "https://img.example.com/cover320.jpg 320w,https://img.example.com/cover640.jpg 640w,https://img.example.com/cover960.jpg 960w,"
	got := bestSrcset(srcset)
	if got != "https://img.example.com/cover960.jpg" {
		t.Errorf("bestSrcset = %q, want 960w URL", got)
	}
}

const listingHTML = `<html><body>
<div class="page-item-dropdown"><button>1 of 3</button></div>
<figure class=" ">
    <div class="img-wrapper">
        <a href="/video/watch/12345/test-scene-s1e1">
            <picture>
                <img data-srcset="https://images.example.com/cover320.jpg 320w,https://images.example.com/cover960.jpg 960w," class="lazyload content-grid-image" alt="Test Scene">
            </picture>
            <div data-preview-src="https://videos.example.com/preview.mp4"></div>
        </a>
    </div>
    <figcaption>
        <div class="caption-header">
            <span class="title"><a href="/video/watch/12345/test-scene-s1e1">Test Scene - S1:E1</a></span>
        </div>
        <div class="models ">
            <a class="model" href="/model/profile/100/alice">Alice</a>
            <a class="model" href="/model/profile/200/bob">Bob</a>
        </div>
        <a href="https://momsteachsex.com" class="site-link">MomsTeachSex</a>
        &ndash; <span class="date">Apr 20, 2026</span>
    </figcaption>
</figure>
<figure class=" ">
    <div class="img-wrapper">
        <a href="/video/watch/12344/second-scene-s2e3">
            <picture>
                <img data-srcset="https://images.example.com/cover2_960.jpg 960w," class="lazyload content-grid-image" alt="Second Scene">
            </picture>
        </a>
    </div>
    <figcaption>
        <div class="caption-header">
            <span class="title"><a href="/video/watch/12344/second-scene-s2e3">Second Scene - S2:E3</a></span>
        </div>
        <div class="models ">
            <a class="model" href="/model/profile/300/carol">Carol</a>
        </div>
        <a class="site-link">Nubiles-Porn</a>
        &ndash; <span class="date">Apr 18, 2026</span>
    </figcaption>
</figure>
<div class="page-item-dropdown"><button>1 of 3</button></div>
</body></html>`

const detailHTML = `<html><head>
<meta name="description" content="A detailed description of the scene.">
<meta name="keywords" content="Big Boobs,Blowjob,Brunette,Milf">
<meta property="og:image" content="https://images.example.com/og_cover960.jpg">
</head><body></body></html>`

func TestFetchListing(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, listingHTML)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	entries, totalPages, err := s.fetchListing(context.Background(), ts.URL+"/video/gallery")
	if err != nil {
		t.Fatal(err)
	}

	if totalPages != 3 {
		t.Errorf("totalPages = %d, want 3", totalPages)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d, want 2", len(entries))
	}

	e := entries[0]
	if e.id != "12345" {
		t.Errorf("id = %q, want 12345", e.id)
	}
	if e.title != "Test Scene - S1:E1" {
		t.Errorf("title = %q", e.title)
	}
	if e.thumbnail != "https://images.example.com/cover960.jpg" {
		t.Errorf("thumbnail = %q", e.thumbnail)
	}
	if e.preview != "https://videos.example.com/preview.mp4" {
		t.Errorf("preview = %q", e.preview)
	}
	if len(e.performers) != 2 || e.performers[0] != "Alice" {
		t.Errorf("performers = %v", e.performers)
	}
	if e.subSite != "MomsTeachSex" {
		t.Errorf("subSite = %q", e.subSite)
	}
	if e.date != "Apr 20, 2026" {
		t.Errorf("date = %q", e.date)
	}
}

func TestFetchDetail(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprint(w, detailHTML)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	entry := listEntry{
		id: "12345", title: "Test Scene - S1:E1",
		url:        "/video/watch/12345/test-scene-s1e1",
		thumbnail:  "https://images.example.com/cover960.jpg",
		performers: []string{"Alice"}, subSite: "MomsTeachSex",
		date: "Apr 20, 2026",
	}

	scene, err := s.fetchDetail(context.Background(), ts.URL, entry)
	if err != nil {
		t.Fatal(err)
	}

	if scene.Description != "A detailed description of the scene." {
		t.Errorf("Description = %q", scene.Description)
	}
	if len(scene.Tags) != 4 || scene.Tags[0] != "Big Boobs" {
		t.Errorf("Tags = %v", scene.Tags)
	}
	if scene.Thumbnail != "https://images.example.com/og_cover960.jpg" {
		t.Errorf("Thumbnail = %q (should be og:image)", scene.Thumbnail)
	}
	if scene.Date.Format("2006-01-02") != "2026-04-20" {
		t.Errorf("Date = %v", scene.Date)
	}
	if scene.Studio != "MomsTeachSex" {
		t.Errorf("Studio = %q", scene.Studio)
	}
}

func TestListScenes(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video/gallery":
			_, _ = fmt.Fprint(w, listingHTML)
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 2})
	if err != nil {
		t.Fatal(err)
	}

	scenes := testutil.CollectScenes(t, ch)

	if len(scenes) != 2 {
		t.Errorf("got %d scenes, want 2", len(scenes))
	}
}

func TestListScenesModelProfile(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/model/profile/100/alice":
			_, _ = fmt.Fprint(w, listingHTML)
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL+"/model/profile/100/alice", scraper.ListOpts{Workers: 1})
	if err != nil {
		t.Fatal(err)
	}

	scenes := testutil.CollectScenes(t, ch)
	if len(scenes) != 2 {
		t.Errorf("got %d scenes, want 2", len(scenes))
	}
}

func TestListScenesKnownIDs(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/video/gallery":
			_, _ = fmt.Fprint(w, listingHTML)
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{
		Workers:  1,
		KnownIDs: map[string]bool{"12344": true},
	})
	if err != nil {
		t.Fatal(err)
	}

	scenes, stoppedEarly := testutil.CollectScenesWithStop(t, ch)

	if !stoppedEarly {
		t.Error("expected StoppedEarly signal")
	}
	if len(scenes) != 1 || scenes[0].ID != "12345" {
		t.Errorf("got ids %v, want [12345]", scenes)
	}
}

// Performer and sub-site names come from the same markup as title and
// description, so an ampersand arrives as `&amp;` there too.
func TestFetchListingUnescapesPerformersAndSubSite(t *testing.T) {
	page := `<html><body>
<figure class=" ">
    <div class="img-wrapper">
        <a href="/video/watch/999/some-scene-s1e1"><picture><img data-srcset="https://images.example.com/c960.jpg 960w," alt="x"></picture></a>
    </div>
    <figcaption>
        <div class="caption-header"><span class="title"><a href="/video/watch/999/some-scene-s1e1">Some Scene</a></span></div>
        <div class="models ">
            <a class="model" href="/model/profile/1/a">Ren&eacute;e D&#39;Amour</a>
        </div>
        <a class="site-link">Moms &amp; Daughters</a>
        &ndash; <span class="date">Apr 20, 2026</span>
    </figcaption>
</figure>
</body></html>`

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprint(w, page)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	entries, _, err := s.fetchListing(context.Background(), ts.URL+"/video/gallery")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	if got := entries[0].performers; len(got) != 1 || got[0] != "Renée D'Amour" {
		t.Errorf("performers = %v", got)
	}
	if entries[0].subSite != "Moms & Daughters" {
		t.Errorf("subSite = %q", entries[0].subSite)
	}
}

func knownFigure(id int) string {
	return fmt.Sprintf(`<figure class=" "><div class="img-wrapper"><a href="/video/watch/%d/s-%d"><picture><img data-src="https://i.example.com/%d.jpg"></picture></a></div><figcaption><div class="caption-header"><span class="title"><a href="/video/watch/%d/s-%d">Scene %d</a></span></div><span class="date">Apr 20, 2026</span></figcaption></figure>`, id, id, id, id, id, id)
}

func TestKnownScenesRoundTrip(t *testing.T) {
	for _, path := range []string{"", "/model/profile/100/alice"} {
		t.Run("walk"+path, func(t *testing.T) {
			var mu sync.Mutex
			counts := map[string]int{}
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch p := r.URL.Path; {
				case p == "/video/gallery":
					_, _ = fmt.Fprint(w, knownFigure(1001)+knownFigure(1002)+`<button>1 of 2</button>`)
				case p == "/video/gallery/12":
					_, _ = fmt.Fprint(w, knownFigure(1003)+`<button>2 of 2</button>`)
				case p == "/model/profile/100/alice":
					_, _ = fmt.Fprint(w, knownFigure(1001)+knownFigure(1002)+knownFigure(1003))
				case strings.HasPrefix(p, "/video/watch/"):
					mu.Lock()
					counts[strings.Split(p, "/")[3]]++
					mu.Unlock()
					_, _ = fmt.Fprint(w, detailHTML)
				default:
					http.NotFound(w, r)
				}
			}))
			defer ts.Close()

			s := &Scraper{client: ts.Client()}
			run := func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
				return s.ListScenes(context.Background(), ts.URL+path, o)
			}
			first := testutil.KnownRoundTrip(t, run, scraper.ListOpts{Workers: 1})
			if got := counts[first[0].ID]; got != 1 {
				t.Errorf("scene %s: %d detail requests, want 1 (known in runs 2 and 3)", first[0].ID, got)
			}

			// The page holding a known card is finished, not cut off there.
			ch, err := run(scraper.ListOpts{Workers: 1, KnownScenes: map[scraper.SceneKey]bool{{SiteID: "nubiles", ID: "1001"}: true}})
			if err != nil {
				t.Fatal(err)
			}
			got, stopped := testutil.CollectScenesWithStop(t, ch)
			if len(got) == 0 || got[0].ID != "1002" || !stopped {
				t.Errorf("got %d scenes, stopped = %v; want 1002 after the known 1001", len(got), stopped)
			}
		})
	}
}

func TestFailedDetailKeepsTitledSceneMarked(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/video/gallery":
			_, _ = fmt.Fprint(w, listingHTML)
		case strings.Contains(r.URL.Path, "/12345/"):
			w.WriteHeader(http.StatusNotFound)
		default:
			_, _ = fmt.Fprint(w, detailHTML)
		}
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 2})
	if err != nil {
		t.Fatal(err)
	}
	var marked, complete, errs int
	for res := range ch {
		switch res.Kind {
		case scraper.KindScene:
			switch {
			case res.Scene.ID == "12345" && res.Scene.DetailMissing && res.Scene.Title != "" && res.Err != nil:
				marked++
			case !res.Scene.DetailMissing:
				complete++
			}
		case scraper.KindError:
			errs++
		}
	}
	if marked != 1 || complete != 1 || errs != 0 {
		t.Errorf("marked=%d complete=%d separate errors=%d, want 1, 1, 0", marked, complete, errs)
	}
}

func TestUnreadableDateIsReported(t *testing.T) {
	listing := strings.Replace(listingHTML, "Apr 20, 2026", "Sept 20, 2026", 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/video/gallery" {
			_, _ = fmt.Fprint(w, listing)
			return
		}
		_, _ = fmt.Fprint(w, detailHTML)
	}))
	defer ts.Close()

	s := &Scraper{client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{Workers: 2})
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
			if res.Err != nil {
				errs++
				if scraper.Classify(res.Err) != scraper.FailureParse {
					t.Errorf("error %v is not a parse failure", res.Err)
				}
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

func TestBlockedOrUnreadableListingIsAnError(t *testing.T) {
	const orphan = `<div><a href="/video/watch/1/x">x</a></div>`
	for _, tc := range []struct {
		name, path, body string
		want             scraper.FailureKind
	}{
		{"challenge", "", "challenge", scraper.FailureTransport},
		{"challenge on a model", "/model/profile/100/alice", "challenge", scraper.FailureTransport},
		{"empty listing", "", `<html></html>`, scraper.FailureParse},
		{"empty category", "/video/category/3/milf", `<html></html>`, scraper.FailureParse},
		{"cards changed", "/model/profile/100/alice", orphan, scraper.FailureParse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.URL.Path == "/turnstile/challenge":
					_, _ = fmt.Fprint(w, `<title>Security Check</title>`)
				case tc.body == "challenge":
					http.Redirect(w, r, "/turnstile/challenge?r=x", http.StatusFound)
				default:
					_, _ = fmt.Fprint(w, tc.body)
				}
			}))
			defer ts.Close()

			s := &Scraper{client: ts.Client()}
			ch, err := s.ListScenes(context.Background(), ts.URL+tc.path, scraper.ListOpts{Workers: 1})
			if err != nil {
				t.Fatal(err)
			}
			var errs []error
			for res := range ch {
				if res.Kind == scraper.KindScene {
					t.Errorf("unexpected scene %s", res.Scene.ID)
				}
				if res.Err != nil {
					errs = append(errs, res.Err)
				}
			}
			if len(errs) != 1 || scraper.Classify(errs[0]) != tc.want {
				t.Fatalf("errs = %v, want one of kind %v", errs, tc.want)
			}
			if got := errors.Is(errs[0], httpx.ErrBotCheck); got != (tc.body == "challenge") {
				t.Errorf("errors.Is(ErrBotCheck) = %v for %v", got, errs[0])
			}
		})
	}
}

func TestRequestsCarryNoBrowserHeaders(t *testing.T) {
	var got http.Header
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = fmt.Fprint(w, "ok")
	}))
	defer ts.Close()

	if _, err := (&Scraper{client: ts.Client()}).fetchHTML(context.Background(), ts.URL); err != nil {
		t.Fatal(err)
	}
	if got.Get("User-Agent") != httpx.UserAgentFirefox {
		t.Errorf("User-Agent = %q", got.Get("User-Agent"))
	}
	for name := range got {
		if strings.HasPrefix(name, "Sec-") || name == "Upgrade-Insecure-Requests" || name == "Dnt" {
			t.Errorf("sends %s", name)
		}
	}
}
