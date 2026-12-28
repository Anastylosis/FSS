package innofsin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func natsFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// natsScraper serves the CMS offline, with sets as the sets response.
func natsScraper(t *testing.T, sets string) *siteScraper {
	t.Helper()
	cfg := sites[1]
	page, servers := natsFixture(t, "nats_page.json"), natsFixture(t, "nats_servers.json")
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-NATS-cms-area-id") != cfg.cmsAreaID {
			_, _ = w.Write([]byte(`{"success":false,"error":"no area"}`))
			return
		}
		switch r.URL.Path {
		case "/content/page":
			_, _ = w.Write([]byte(page))
		case "/content/servers":
			_, _ = w.Write([]byte(servers))
		case "/content/sets":
			if got := r.URL.Query().Get("cms_block_id"); got != "100888" {
				t.Errorf("cms_block_id = %q, want the first set_list block", got)
			}
			_, _ = w.Write([]byte(sets))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)
	return &siteScraper{cfg: cfg, client: ts.Client(), natsBase: ts.URL}
}

func collectNATS(t *testing.T, s *siteScraper, opts scraper.ListOpts) (scenes []models.Scene, errs []error, stopped bool) {
	t.Helper()
	ch, err := s.ListScenes(context.Background(), "https://richardmannsworld.com/", opts)
	if err != nil {
		t.Fatal(err)
	}
	for r := range ch {
		switch r.Kind {
		case scraper.KindScene:
			scenes = append(scenes, r.Scene)
		case scraper.KindError:
			errs = append(errs, r.Err)
		case scraper.KindStoppedEarly:
			stopped = true
		}
	}
	return scenes, errs, stopped
}

func TestNATSListScenes(t *testing.T) {
	scenes, errs, stopped := collectNATS(t, natsScraper(t, natsFixture(t, "nats_sets.json")), scraper.ListOpts{})
	if len(errs) != 0 || stopped || len(scenes) != 2 {
		t.Fatalf("scenes=%d errs=%v stopped=%v", len(scenes), errs, stopped)
	}
	sc := scenes[0]
	if sc.ID != "cms-229" || sc.SiteID != "richardmannsworld" || sc.Title != "Mann After Dark 11" {
		t.Errorf("ID/SiteID/Title = %q/%q/%q", sc.ID, sc.SiteID, sc.Title)
	}
	if sc.URL != "https://richardmannsworld.com/video/mann-after-dark-11" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Date.Format("2006-01-02") != "2026-12-26" || sc.Duration != 1196 {
		t.Errorf("date/duration = %v/%d", sc.Date, sc.Duration)
	}
	if !slices.Equal(sc.Performers, []string{"Rachel Luxe"}) {
		t.Errorf("Performers = %v", sc.Performers)
	}
	if !strings.HasPrefix(sc.Thumbnail, "https://nats.innofsincash.com/cms_images/") ||
		!strings.Contains(sc.Thumbnail, ".thumb-700-467-") || !strings.HasSuffix(sc.Thumbnail, "&s=SIGNATURE") {
		t.Errorf("Thumbnail = %q, want the largest one, signed", sc.Thumbnail)
	}
}

func TestNATSKnownRoundTrip(t *testing.T) {
	s := natsScraper(t, natsFixture(t, "nats_sets.json"))
	testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
		return s.ListScenes(context.Background(), "https://richardmannsworld.com/", o)
	}, scraper.ListOpts{})
}

func TestNATSUnusableSetsAreParseErrors(t *testing.T) {
	full := natsFixture(t, "nats_sets.json")
	cases := map[string]struct {
		sets   string
		scenes int
	}{
		"empty":     {`{"success":true,"total_count":"0","sets":[]}`, 0},
		"refused":   {`{"success":false,"error":"nope"}`, 0},
		"not JSON":  {`<html></html>`, 0},
		"truncated": {strings.Replace(full, `"total_count": "2"`, `"total_count": "9"`, 1), 2},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			scenes, errs, _ := collectNATS(t, natsScraper(t, c.sets), scraper.ListOpts{})
			if len(scenes) != c.scenes || len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
				t.Errorf("scenes=%d errs=%v, want %d and one parse error", len(scenes), errs, c.scenes)
			}
		})
	}
}

func TestEmptyPostListIsAParseError(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("[]"))
	}))
	defer ts.Close()
	s := &siteScraper{cfg: sites[0], client: ts.Client()}
	ch, err := s.ListScenes(context.Background(), ts.URL, scraper.ListOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var errs []error
	for r := range ch {
		if r.Kind == scraper.KindError {
			errs = append(errs, r.Err)
		}
	}
	if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
		t.Errorf("errs = %v, want one parse error", errs)
	}
}
