package extrememoviepassutil

import (
	"context"
	"reflect"
	"regexp"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

func newOldTour(base string) *Scraper {
	return New(SiteConfig{ID: "smutbuttxxx", SiteBase: base, Studio: "SmutButtXXX", MatchRe: regexp.MustCompile(`.*`), OldTour: true})
}

const noCards = `<html><body><div class="pagination"></div></body></html>`

func TestOldTour_catalogue(t *testing.T) {
	base, asked := serve(t, map[string]string{
		"/tour/categories/movies/1/latest/": fixture(t, "nats.html"),
		"/tour/categories/movies/2/latest/": noCards,
	})
	scenes, errs := collect(t, newOldTour(base), base+"/tour/", scraper.ListOpts{})
	if len(errs) > 0 || len(scenes) != 2 || len(*asked) != 2 {
		t.Fatalf("scenes = %d, errs = %v, asked %v", len(scenes), errs, *asked)
	}
	got := scenes[0]
	got.ScrapedAt = time.Time{}
	want := models.Scene{
		ID: "67", SiteID: "smutbuttxxx", StudioURL: base + "/tour/", Studio: "SmutButtXXX",
		Title:      "Layla Goes Anal Strapon",
		URL:        "https://www.smutbuttxxx.com/tour/trailers/Layla-Goes-Anal-Strapon.html",
		Thumbnail:  base + "/tour/content//contentthumbs/07/87/787-1x.jpg",
		Date:       time.Date(2018, 8, 24, 0, 0, 0, 0, time.UTC),
		Duration:   25*60 + 27,
		Performers: []string{"Jodie Taylor", "Layla Price"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("scene = %+v\nwant    %+v", got, want)
	}
	// Its meta line counts photos before the runtime.
	if scenes[1].ID != "11" || scenes[1].Duration != 32*60+37 {
		t.Errorf("second scene = %+v", scenes[1])
	}
}

func TestOldTour_noCardsIsAnError(t *testing.T) {
	base, _ := serve(t, map[string]string{
		"/tour/categories/movies/1/latest/": noCards,
		"/tour/models/Nobody.html":          noCards,
	})
	for _, u := range []string{base, base + "/tour/models/Nobody.html"} {
		_, errs := collect(t, newOldTour(base), u, scraper.ListOpts{})
		if len(errs) != 1 || scraper.Classify(errs[0]) != scraper.FailureParse {
			t.Errorf("%s: errs = %v", u, errs)
		}
	}
}

func TestOldTour_knownRoundTrip(t *testing.T) {
	base, _ := serve(t, map[string]string{
		"/tour/categories/movies/1/latest/": fixture(t, "nats.html"),
		"/tour/categories/movies/2/latest/": noCards,
		"/tour/models/LaylaPrice.html":      fixture(t, "nats.html"),
	})
	for _, studioURL := range []string{base, base + "/tour/models/LaylaPrice.html"} {
		testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
			return newOldTour(base).ListScenes(context.Background(), studioURL, o)
		}, scraper.ListOpts{})
	}
}

func TestEstimateTotal(t *testing.T) {
	if got := estimateTotal([]byte(fixture(t, "nats.html")), 20); got != 40 {
		t.Errorf("estimateTotal = %d, want 40", got)
	}
}
