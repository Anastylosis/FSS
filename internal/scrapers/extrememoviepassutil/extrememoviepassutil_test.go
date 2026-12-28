package extrememoviepassutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// serve answers each "path?query" with its page, 404s the rest and records
// what was asked for.
func serve(t *testing.T, pages map[string]string) (string, *[]string) {
	t.Helper()
	var asked []string
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.URL.RequestURI())
		body, ok := pages[r.URL.RequestURI()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, body)
	}))
	t.Cleanup(ts.Close)
	return ts.URL, &asked
}

func newSite(base string) *Scraper {
	return New(SiteConfig{ID: "sexycuckold", SiteBase: base, Studio: "SexyCuckold", MatchRe: regexp.MustCompile(`.*`)})
}

func collect(t *testing.T, s *Scraper, studioURL string, opts scraper.ListOpts) ([]models.Scene, []error) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), studioURL, opts)
	if err != nil {
		t.Fatal(err)
	}
	var scenes []models.Scene
	var errs []error
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			errs = append(errs, r.Err)
		}
	}
	return scenes, errs
}

func page(items string, totalPages int) string {
	return fmt.Sprintf(`<script id="__NEXT_DATA__" type="application/json">{"props":{"pageProps":{"contents":{"total":9,"total_pages":%d,"data":[%s]}}}}</script>`, totalPages, items)
}

func TestCatalogue(t *testing.T) {
	base, asked := serve(t, map[string]string{
		"/videos?page=1": fixture(t, "videos_p1.html"),
		"/videos?page=2": fixture(t, "videos_p2.html"),
	})
	studioURL := base + "/tour/categories/movies/1/latest/"
	scenes, errs := collect(t, newSite(base), studioURL, scraper.ListOpts{})
	if len(errs) > 0 {
		t.Fatalf("errors: %v", errs)
	}
	if len(scenes) != 3 || !reflect.DeepEqual(*asked, []string{"/videos?page=1", "/videos?page=2"}) {
		t.Fatalf("%d scenes, asked %v", len(scenes), *asked)
	}
	got := scenes[1]
	if got.ScrapedAt.IsZero() {
		t.Error("ScrapedAt not set")
	}
	got.ScrapedAt = time.Time{}
	want := models.Scene{
		ID: "her-first-bbc-cuckold-lesson", SiteID: "sexycuckold", StudioURL: studioURL, Studio: "SexyCuckold",
		Title: "her first bbc cuckold lesson", URL: base + "/videos/her-first-bbc-cuckold-lesson",
		Thumbnail:  "https://thumbs.vidzflix.yppcdn.com/6/a/4/e/9/6a4e9a9ead0fb/featured_103423.jpg",
		Date:       time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC),
		Duration:   2215,
		Performers: []string{"Ellie Wain"},
		Tags:       got.Tags,
		Views:      11456,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scene = %+v\nwant    %+v", got, want)
	}
	if len(got.Tags) == 0 || strings.Contains(strings.Join(got.Tags, ","), "Movies") {
		t.Errorf("Tags = %q", got.Tags)
	}
}

// Without a page count the walk ends on the first page without scenes.
func TestCatalogue_endsOnEmptyPage(t *testing.T) {
	base, asked := serve(t, map[string]string{
		"/videos?page=1": page(`{"id":1,"slug":"a","title":"A"}`, 0),
		"/videos?page=2": page("", 0),
	})
	scenes, errs := collect(t, newSite(base), base, scraper.ListOpts{})
	if len(scenes) != 1 || len(errs) != 0 || len(*asked) != 2 {
		t.Fatalf("scenes = %d, errs = %v, asked %v", len(scenes), errs, *asked)
	}
}

func TestUnreadablePagesAreErrors(t *testing.T) {
	one := page(`{"id":1,"slug":"a","title":"A"}`, 3)
	for name, pages := range map[string]map[string]string{
		"no page data":        {"/videos?page=1": "<html>redesigned</html>"},
		"bad JSON":            {"/videos?page=1": `<script id="__NEXT_DATA__">{"props":[</script>`},
		"moved notice":        {"/videos?page=1": `<script id="__NEXT_DATA__">{"props":{"pageProps":{}}}</script>`},
		"empty first page":    {"/videos?page=1": page("", 0)},
		"hole in the listing": {"/videos?page=1": one, "/videos?page=2": page("", 3)},
		"no scene ID":         {"/videos?page=1": page(`{"id":1,"title":"A"}`, 1)},
	} {
		base, _ := serve(t, pages)
		_, errs := collect(t, newSite(base), base, scraper.ListOpts{})
		if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
			t.Errorf("%s: errs = %v", name, errs)
		}
	}
	base, _ := serve(t, map[string]string{"/models/nobody": `<script id="__NEXT_DATA__">{"props":{"pageProps":{"model_contents":[]}}}</script>`})
	if _, errs := collect(t, newSite(base), base+"/models/nobody", scraper.ListOpts{}); len(errs) != 1 {
		t.Errorf("empty model page: errs = %v", errs)
	}
}

func TestUnreadableDateKeepsTheScene(t *testing.T) {
	base, _ := serve(t, map[string]string{"/videos?page=1": page(`{"id":1,"slug":"a","title":"A","publish_date":"28.12.2026"}`, 1)})
	scenes, errs := collect(t, newSite(base), base, scraper.ListOpts{})
	if len(scenes) != 1 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "28.12.2026") {
		t.Fatalf("scenes = %d, errs = %v", len(scenes), errs)
	}
}

// Old model URLs carry a capitalised slug; the new site 404s on it.
func TestModelURLs(t *testing.T) {
	base, _ := serve(t, map[string]string{"/models/asya-murkovski": fixture(t, "model.html")})
	for _, path := range []string{"/tour/models/Asya-Murkovski.html", "/models/asya-murkovski", "/models/asya-murkovski/"} {
		scenes, errs := collect(t, newSite(base), base+path, scraper.ListOpts{})
		if len(errs) > 0 || len(scenes) != 1 || scenes[0].ID != "busty-teen-cuckold-fucked" || scenes[0].StudioURL != base+path {
			t.Errorf("%s: scenes = %+v, errs = %v", path, scenes, errs)
		}
	}
}

func TestSinglePath(t *testing.T) {
	for u, want := range map[string]string{
		"https://x.com/":                              "",
		"https://x.com/models":                        "",
		"https://x.com/tour/models/1/popular/":        "",
		"https://x.com/tour/models/Asya.html?nats=1":  "/models/asya",
		"https://x.com/granny/model-lila-storm.php":   "/models/lila-storm",
		"https://x.com/dvds":                          "",
		"https://x.com/dvds/granny-loves-black-04":    "/dvds/granny-loves-black-04",
		"https://x.com/tour/categories/movies/2/new/": "",
	} {
		if got := singlePath(u); got != want {
			t.Errorf("singlePath(%q) = %q, want %q", u, got, want)
		}
	}
}

// A closed site is read from the hub: its studio page, and on model pages only
// the scenes that belong to it.
func TestHub(t *testing.T) {
	hub, asked := serve(t, map[string]string{
		"/studios/pornonstage.com?page=1": fixture(t, "hub_studio.html"),
		"/models/mixed":                   fixture(t, "hub_model.html"),
	})
	s := New(SiteConfig{ID: "pornonstage", SiteBase: "https://www.pornonstage.com", Studio: "Porn On Stage", MatchRe: regexp.MustCompile(`.*`), Hub: hub})

	scenes, errs := collect(t, s, "https://www.pornonstage.com/tour/", scraper.ListOpts{})
	if len(errs) > 0 || len(scenes) != 2 {
		t.Fatalf("scenes = %d, errs = %v, asked %v", len(scenes), errs, *asked)
	}
	if sc := scenes[0]; sc.SiteID != "pornonstage" || sc.Studio != "Porn On Stage" || sc.URL != hub+"/videos/"+sc.ID {
		t.Errorf("scene = %+v", sc)
	}

	scenes, errs = collect(t, s, "https://www.pornonstage.com/tour/models/Mixed.html", scraper.ListOpts{})
	if len(errs) > 0 || len(scenes) != 1 || scenes[0].ID != "sluts-trying-dildo-live-1" {
		t.Errorf("model scenes = %+v, errs = %v", scenes, errs)
	}
}

func TestKnownRoundTrip(t *testing.T) {
	base, _ := serve(t, map[string]string{
		"/videos?page=1":         fixture(t, "videos_p1.html"),
		"/videos?page=2":         fixture(t, "videos_p2.html"),
		"/models/asya-murkovski": fixture(t, "model.html"),
	})
	for _, studioURL := range []string{base, base + "/models/asya-murkovski"} {
		testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
			return newSite(base).ListScenes(context.Background(), studioURL, o)
		}, scraper.ListOpts{})
	}
}

func TestCancel(t *testing.T) {
	base, _ := serve(t, map[string]string{
		"/videos?page=1": fixture(t, "videos_p1.html"),
		"/videos?page=2": fixture(t, "videos_p2.html"),
	})
	testutil.AssertCancellable(t, newSite(base), base, scraper.ListOpts{})
}

func TestDescription(t *testing.T) {
	for _, c := range []struct{ raw, title, want string }{
		{"Sc 4k Stan005 Asya Murkovski 01", "busty teen", ""},
		{"Mbv Tbv 06 03 Audrey Hollander-katin-railee Dean-genisis Sky 01", "t", ""},
		{"MILF Seduces A Youngster", "MILF seduces a youngster", ""},
		{"Lacey meets T-Girl Nikki for a pounding!", "t", "Lacey meets T-Girl Nikki for a pounding!"},
		{"skinny fetish gilf gets extreme rough pov by her crazy toyboy at home\n\nClick her for Free Trailer", "t", "skinny fetish gilf gets extreme rough pov by her crazy toyboy at home"},
		{"", "", ""},
	} {
		if got := description(c.raw, c.title); got != c.want {
			t.Errorf("description(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}
