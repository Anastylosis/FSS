package pervcityutil

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/scraper"
)

func newPervCity() *Scraper {
	return New(SiteConfig{SiteID: "pervcity", Domain: "pervcity.com", Host: "https://pervcity.com", StudioName: "PervCity", PathStem: "updates"})
}

func newAnalOverdose() *Scraper {
	return New(SiteConfig{SiteID: "analoverdose", Domain: "analoverdose.com", Host: "https://analoverdose.com", StudioName: "Anal Overdose", PathStem: "movies"})
}

// pervCityFixture mirrors a real pervcity.com card: videoContent container,
// <h2> title, an absolute trailer href, a date div, "Runtime: MM:SS minutes",
// and a <p> description. Pagination links seed estimateTotal.
const pervCityFixture = `
<div class="paginate"><a href="/categories/updates_2_d.html">2</a> <a href="/categories/updates_132_d.html">Last</a></div>
<div class="videoBlock">
	<div class="videoPic"><a  href="https://pervcity.com/trailers/Tattooed-Baddie-Naomi-Korae-Loves-The-Taste-Of-Hardcore-Anal-Pounding.html" onclick="tload('/trailers/uha-0450-us.mp4'); return false;">
<img id="set-target-1623" class=" stdimage thumbs" src="https://c758cac692.mjedge.net/content/contentthumbs/05/24/30524-1x.jpg?expires=1&l=41&token=abc" src0_1x="https://c758cac692.mjedge.net/content/contentthumbs/05/24/30524-1x.jpg?expires=1&l=41&token=abc" cnt="1" v="0" />		<span class="badge badge--4k"></span>		</a>
	</div>
	<div class="videoContent">
		<h2><a  href="https://pervcity.com/trailers/Tattooed-Baddie-Naomi-Korae-Loves-The-Taste-Of-Hardcore-Anal-Pounding.html" onclick="return false;">Tattooed Baddie Naomi Korae Loves The Taste Of Hardcore Anal Pounding</a></h2>
		<h3>
	<span class="tour_update_models">
		<a href="https://pervcity.com/models/NaomiKorae.html">Naomi Korae</a>, <a href="https://pervcity.com/models/VinceKarter.html">Vince Karter</a>
	</span>
</h3>
		<div class="date">06-25-2026</div>
		<div class="runtime">Runtime:
		40:58 minutes		</div>
		<p>Blushing because of Maestro&rsquo;s compliments, Naomi Korae shyly covers her face.</p>
	</div>
</div>
`

// analOverdoseFixture mirrors a real analoverdose.com card: videoDetails
// container, <h3> title, NO date div, "Runtime: MM:SS" without the "minutes"
// suffix and no <p>. Uses RELATIVE trailer/thumb URLs to exercise absURL.
const analOverdoseFixture = `
<div class="videoBlock">
	<div class="videoPic">
		<a  href="/trailers/Hot-MILF-Nicole-Ends-Her-First-Professional-Anal-With-A-Facial.html" onclick="return false;">
<img id="set-target-1622" class=" stdimage thumbs" src="/content/contentthumbs/05/03/30503-1x.jpg" src0_1x="/content/contentthumbs/05/03/30503-1x.jpg" cnt="1" v="0" />		</a>
	</div>
	<div class="videoDetails">
		<h3><a  href="/trailers/Hot-MILF-Nicole-Ends-Her-First-Professional-Anal-With-A-Facial.html" onclick="return false;">Hot MILF Nicole Ends Her First Professional Anal With A Facial</a></h3>
		<div class="modelList">
	<span class="tour_update_models">
		<a href="https://analoverdose.com/models/HotMILFNicole.html">Hot MILF Nicole</a>, <a href="https://analoverdose.com/models/SoloTheBull.html">Solo The Bull</a>
	</span>
		</div>
		<div class="runtime">Runtime:
		41:06		</div>
	</div>
</div>
`

func TestParsePervCity(t *testing.T) {
	s := newPervCity()
	scenes := s.parseListing([]byte(pervCityFixture), "https://pervcity.com/categories/updates_1_d.html")
	if len(scenes) != 1 {
		t.Fatalf("expected 1 scene, got %d", len(scenes))
	}
	sc := scenes[0]
	if sc.ID != "Tattooed-Baddie-Naomi-Korae-Loves-The-Taste-Of-Hardcore-Anal-Pounding" {
		t.Errorf("ID = %q", sc.ID)
	}
	if sc.URL != "https://pervcity.com/trailers/Tattooed-Baddie-Naomi-Korae-Loves-The-Taste-Of-Hardcore-Anal-Pounding.html" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Title != "Tattooed Baddie Naomi Korae Loves The Taste Of Hardcore Anal Pounding" {
		t.Errorf("Title = %q", sc.Title)
	}
	if sc.SiteID != "pervcity" || sc.Studio != "PervCity" {
		t.Errorf("SiteID/Studio = %q/%q", sc.SiteID, sc.Studio)
	}
	if sc.Date.Format("2006-01-02") != "2026-06-25" {
		t.Errorf("Date = %v", sc.Date)
	}
	if sc.Duration != 40*60+58 {
		t.Errorf("Duration = %d, want %d", sc.Duration, 40*60+58)
	}
	if len(sc.Performers) != 2 || sc.Performers[0] != "Naomi Korae" || sc.Performers[1] != "Vince Karter" {
		t.Errorf("Performers = %v", sc.Performers)
	}
	if sc.Description != "Blushing because of Maestro’s compliments, Naomi Korae shyly covers her face." {
		t.Errorf("Description = %q", sc.Description)
	}
	if sc.Thumbnail != "https://c758cac692.mjedge.net/content/contentthumbs/05/24/30524-1x.jpg?expires=1&l=41&token=abc" {
		t.Errorf("Thumbnail = %q", sc.Thumbnail)
	}
}

func TestParseAnalOverdose(t *testing.T) {
	s := newAnalOverdose()
	scenes := s.parseListing([]byte(analOverdoseFixture), "https://analoverdose.com/categories/movies_1_d.html")
	if len(scenes) != 1 {
		t.Fatalf("expected 1 scene, got %d", len(scenes))
	}
	sc := scenes[0]
	if sc.ID != "Hot-MILF-Nicole-Ends-Her-First-Professional-Anal-With-A-Facial" {
		t.Errorf("ID = %q", sc.ID)
	}
	// Relative href resolved against Host.
	if sc.URL != "https://analoverdose.com/trailers/Hot-MILF-Nicole-Ends-Her-First-Professional-Anal-With-A-Facial.html" {
		t.Errorf("URL = %q", sc.URL)
	}
	if sc.Title != "Hot MILF Nicole Ends Her First Professional Anal With A Facial" {
		t.Errorf("Title = %q", sc.Title)
	}
	if sc.Duration != 41*60+6 {
		t.Errorf("Duration = %d, want %d", sc.Duration, 41*60+6)
	}
	if len(sc.Performers) != 2 || sc.Performers[0] != "Hot MILF Nicole" || sc.Performers[1] != "Solo The Bull" {
		t.Errorf("Performers = %v", sc.Performers)
	}
	// No date or description on this template.
	if !sc.Date.IsZero() {
		t.Errorf("Date should be zero, got %v", sc.Date)
	}
	if sc.Description != "" {
		t.Errorf("Description should be empty, got %q", sc.Description)
	}
	// Relative thumb resolved against Host.
	if sc.Thumbnail != "https://analoverdose.com/content/contentthumbs/05/03/30503-1x.jpg" {
		t.Errorf("Thumbnail = %q", sc.Thumbnail)
	}
}

func TestEstimateTotal(t *testing.T) {
	if got := estimateTotal([]byte(pervCityFixture), "updates"); got != 132*perPage {
		t.Errorf("estimateTotal = %d, want %d", got, 132*perPage)
	}
	// Stem must match: "movies" finds nothing in the pervcity fixture.
	if got := estimateTotal([]byte(pervCityFixture), "movies"); got != 0 {
		t.Errorf("estimateTotal(movies) = %d, want 0", got)
	}
}

func TestMatchesURL(t *testing.T) {
	pc := newPervCity()
	ao := newAnalOverdose()
	if !pc.MatchesURL("https://pervcity.com/categories/updates_1_d.html") {
		t.Error("pc should match pervcity.com")
	}
	if pc.MatchesURL("https://analoverdose.com/categories/movies_1_d.html") {
		t.Error("pc should not match analoverdose.com")
	}
	if !ao.MatchesURL("https://www.analoverdose.com/models/HotMILFNicole.html") {
		t.Error("ao should match www.analoverdose.com")
	}
}

const pervCity2026Fixture = `<div class="videoBlock" data-setid="1645">
	<div class="videoPic">
		<a href="https://pervcity.com/trailers/Tattooed-Bombshell-Cashley-Cakes.html" aria-label="Watch">
<img id="set-target-1645" class=" stdimage thumbs" src0_1x="https://cdn.example.com/31010-1x.jpg" /></a>
		<span class="videoPic__runtime">40:06</span>	</div>
	<div class="videoContent">
		<h3><a href="https://pervcity.com/trailers/Tattooed-Bombshell-Cashley-Cakes.html">Tattooed Bombshell Cashley Cakes</a></h3>
		<h4><span class="tour_update_models">
		<a href="https://pervcity.com/models/CashleyCakes.html">Cashley Cakes</a>, <a href="https://pervcity.com/models/RicoReyes.html">Rico Reyes</a>
	</span></h4>
		<div class="mc-cardmeta">
			<span class="date">11-26-2026</span>
			<span>34 photos</span>		</div>
	</div>
</div>
`

func TestParsePervCity2026Cards(t *testing.T) {
	scenes := newPervCity().parseListing([]byte(pervCity2026Fixture), "https://pervcity.com/categories/updates_1_d.html")
	if len(scenes) != 1 {
		t.Fatalf("expected 1 scene, got %d", len(scenes))
	}
	sc := scenes[0]
	if sc.Title != "Tattooed Bombshell Cashley Cakes" || sc.Date.Format("2006-01-02") != "2026-11-26" ||
		sc.Duration != 40*60+6 || len(sc.Performers) != 2 || sc.Thumbnail != "https://cdn.example.com/31010-1x.jpg" {
		t.Errorf("scene = %+v", sc)
	}
}

// Both walks must stop on KnownScenes alone; the model page finishes its cards
// before reporting the stop.
func TestKnownScenesRoundTrip(t *testing.T) {
	card := func(slug string) string {
		return fmt.Sprintf(`<div class="videoBlock"><a href="/trailers/%[1]s.html">x</a><h3><a href="/trailers/%[1]s.html">Title %[1]s</a></h3></div>`, slug)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "movies_1_d.html"), strings.HasSuffix(r.URL.Path, "/models/Someone.html"):
			_, _ = fmt.Fprint(w, card("one")+card("two"))
		case strings.HasSuffix(r.URL.Path, "movies_2_d.html"):
			_, _ = fmt.Fprint(w, card("three"))
		default:
			_, _ = fmt.Fprint(w, "<html></html>")
		}
	}))
	defer ts.Close()

	s := New(SiteConfig{SiteID: "analoverdose", Domain: "analoverdose.com", Host: ts.URL, StudioName: "Anal Overdose", PathStem: "movies"})
	s.Client = ts.Client()
	for _, studioURL := range []string{ts.URL + "/", ts.URL + "/models/Someone.html"} {
		testutil.KnownRoundTrip(t, func(o scraper.ListOpts) (<-chan scraper.SceneResult, error) {
			return s.ListScenes(context.Background(), studioURL, o)
		}, scraper.ListOpts{})
	}
}
