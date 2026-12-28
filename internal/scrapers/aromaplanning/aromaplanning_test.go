package aromaplanning

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/products.csv")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestMatchesURL(t *testing.T) {
	s := New()
	for _, u := range []string{
		"https://www.aroma-p.com/",
		"https://aroma-p.com",
		"http://www.aroma-p.com/works/list/label/1/",
		"https://www.aroma-p.com/result?label=AROMA-J",
	} {
		if !s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = false", u)
		}
	}
	for _, u := range []string{
		"https://www.aroma-p.com.evil.test/",
		"https://example.com/aroma-p.com",
		"https://www.aroma.com/",
	} {
		if s.MatchesURL(u) {
			t.Errorf("MatchesURL(%q) = true", u)
		}
	}
}

func TestResolveFilter(t *testing.T) {
	cases := map[string]filter{
		"https://www.aroma-p.com/":                                         {},
		"https://www.aroma-p.com/works/list/label/2/":                      {"label", "アロマG-18"},
		"https://www.aroma-p.com/works/list/genre/23/3/":                   {"genre", "乳首責め"},
		"https://www.aroma-p.com/works/list/date/20260922/":                {"release", "2026/9/22"},
		"https://www.aroma-p.com/result?label=%E3%82%A2%E3%83%AD%E3%83%9E": {"label", "アロマ"},
		"https://www.aroma-p.com/result?release=2026/9":                    {"release", "2026/9"},
	}
	for u, want := range cases {
		if got, err := resolveFilter(u); err != nil || got != want {
			t.Errorf("resolveFilter(%q) = %+v, %v, want %+v", u, got, err, want)
		}
	}
	for _, u := range []string{
		"https://www.aroma-p.com/works/list/label/10/",
		"https://www.aroma-p.com/result?keyword=x",
		"https://www.aroma-p.com/result",
	} {
		if _, err := New().ListScenes(context.Background(), u, scraper.ListOpts{}); err == nil {
			t.Errorf("ListScenes(%q) accepted a URL it cannot filter by", u)
		}
	}
}

func newScraper(t *testing.T, body []byte) *Scraper {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != catalogPath {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	s := New()
	s.base = srv.URL
	s.client = srv.Client()
	return s
}

func list(t *testing.T, s *Scraper, u string, opts scraper.ListOpts) (ids string, scenes []scraper.SceneResult, errs []error, stopped bool) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), u, opts)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r)
			got = append(got, r.Scene.ID)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return strings.Join(got, ","), scenes, errs, stopped
}

func TestListScenesWholeCatalogue(t *testing.T) {
	s := newScraper(t, fixture(t))
	ids, scenes, errs, _ := list(t, s, "https://www.aroma-p.com/", scraper.ListOpts{})
	if len(errs) != 0 || ids != "AARM-367,AARM-368,ARMG-001" {
		t.Fatalf("ids = %s errs = %v", ids, errs)
	}
	sc := scenes[0].Scene
	if sc.SiteID != siteID || sc.Studio != studioName || sc.StudioURL != "https://www.aroma-p.com/" {
		t.Errorf("scene = %+v", sc)
	}
	if sc.Title != "唾液エンドレスのじゅるじゅる乳首舐め×トルネード寸止めオイル手コキ6" ||
		!strings.HasPrefix(sc.Description, "唾液たっぷりの乳首舐めに") {
		t.Errorf("title/description = %q %q", sc.Title, sc.Description)
	}
	if got := strings.Join(sc.Performers, ","); got != "もなみ鈴,二宮もも,菜月ひかる,辻井ほのか,花衣つばき,依本しおり" {
		t.Errorf("performers = %q", got)
	}
	if got := strings.Join(sc.Tags, ","); got != "乳首責め,手コキ,寸止め,ローション・オイル,唾液,アクメ・オーガズム" {
		t.Errorf("tags = %q", got)
	}
	if sc.Director != "角脇しげお" || strings.Join(sc.Categories, ",") != "アロマ" ||
		sc.Duration != 7200 || sc.Date.Format("2006-01-02") != "2026-09-22" {
		t.Errorf("scene = %+v", sc)
	}
	if sc.URL != s.base+"/detail?id=AARM-367" || sc.Thumbnail != s.base+"/images/aarm367/aarm367-pm.jpg" {
		t.Errorf("url/thumbnail = %q %q", sc.URL, sc.Thumbnail)
	}
}

func TestListScenesFilters(t *testing.T) {
	s := newScraper(t, fixture(t))
	for u, want := range map[string]string{
		"https://www.aroma-p.com/works/list/date/20260922/":   "AARM-367,AARM-368",
		"https://www.aroma-p.com/works/list/label/2/":         "ARMG-001",
		"https://www.aroma-p.com/works/list/genre/23/":        "AARM-367",
		"https://www.aroma-p.com/result?release=2008/1":       "ARMG-001",
		"https://www.aroma-p.com/result?genre=OL":             "AARM-368",
		"https://www.aroma-p.com/result?actress=もなみ鈴":         "AARM-367",
		"https://www.aroma-p.com/result?series=VIVA!制服JKの尻ずり": "ARMG-001",
	} {
		if ids, _, errs, _ := list(t, s, u, scraper.ListOpts{}); ids != want || len(errs) != 0 {
			t.Errorf("%s: ids = %s errs = %v, want %s", u, ids, errs, want)
		}
	}
}

func TestUnreadableCatalogueIsParseError(t *testing.T) {
	header, _, _ := strings.Cut(string(fixture(t)), "\n")
	for name, body := range map[string]string{
		"html":    "<html></html>",
		"empty":   "",
		"no rows": header + "\n",
	} {
		s := newScraper(t, []byte(body))
		_, scenes, errs, _ := list(t, s, "https://www.aroma-p.com/", scraper.ListOpts{})
		if len(scenes) != 0 || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
			t.Errorf("%s: scenes = %d errs = %v", name, len(scenes), errs)
		}
	}
	s := newScraper(t, fixture(t))
	if _, _, errs, _ := list(t, s, "https://www.aroma-p.com/result?label=nope", scraper.ListOpts{}); len(errs) != 1 {
		t.Errorf("unknown label: errs = %v", errs)
	}
}

func TestKnownRoundTrip(t *testing.T) {
	s := newScraper(t, fixture(t))
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "https://www.aroma-p.com/", o)
	}, scraper.ListOpts{})
}

func TestUnreadableDateIsReportedBesideTheScene(t *testing.T) {
	body := strings.Replace(string(fixture(t)), "2008/1/19", "someday", 1)
	ids, scenes, errs, _ := list(t, newScraper(t, []byte(body)), "https://www.aroma-p.com/works/list/label/2/", scraper.ListOpts{})
	if ids != "ARMG-001" || scenes[0].Scene.DetailMissing || len(errs) != 1 || !scraper.IsNonFatal(errs[0]) {
		t.Errorf("ids = %s errs = %v", ids, errs)
	}
}
