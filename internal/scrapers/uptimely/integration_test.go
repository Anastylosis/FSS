//go:build integration

package uptimely

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
	"github.com/Anastylosis/FSS/internal/scrapers/uptimelyutil"
)

func findSite(id string) siteConfig {
	for _, s := range sites {
		if s.SiteID == id {
			return s
		}
	}
	panic("site not found: " + id)
}

func newTestScraper(cfg siteConfig) *uptimelyutil.Scraper {
	return uptimelyutil.New(uptimelyutil.SiteConfig{
		ID:     cfg.SiteID,
		Studio: cfg.StudioName,
		Domain: cfg.Domain,
		Patterns: []string{
			cfg.Domain + "/works/list/series/{id}",
			cfg.Domain + "/works/list/release",
			cfg.Domain + "/works/list/date/{date}",
			cfg.Domain + "/works/list/genre/{id}",
			cfg.Domain + "/works/list/label/{id}",
			cfg.Domain + "/actress/detail/{id}",
		},
		MatchRe: matchRe(cfg.Domain),
	})
}

func TestLiveHHHGroup(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("hhhgroup")), "https://hhh-av.com/works/list/release", 2)
}

func TestLiveIdeaPocket(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("ideapocket")), "https://ideapocket.com/works/list/release", 2)
}

func TestLiveHonnaka(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("honnaka")), "https://honnaka.jp/works/list/genre/104", 2)
}

func TestLiveKawaii(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("kawaii")), "https://kawaiikawaii.jp/works/list/genre/104", 2)
}

func TestLiveWanzFactory(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("wanzfactory")), "https://wanz-factory.com/works/list/release", 2)
}

func TestLiveOppai(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("oppai")), "https://oppai-av.com/works/list/release", 2)
}

func TestLiveEbody(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("ebody")), "https://av-e-body.com/works/list/release", 2)
}

func TestLiveChijoHeaven(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("chijoheaven")), "https://bi-av.com/works/list/release", 2)
}

func TestLiveTameikeGoro(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("tameikegoro")), "https://tameikegoro.jp/works/list/genre/113", 2)
}

// The bare host is the catalogue mode: the genre index is walked instead of
// the release page, which shows only the newest works.
func TestLiveTameikeGoroCatalogue(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("tameikegoro")), "https://tameikegoro.jp/", 2)
}

// KiraKira's release page empties between monthly releases; a genre listing
// always has works.
func TestLiveKiraKira(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("kirakira")), "https://kirakira-av.com/works/list/genre/202", 2)
}

func TestLiveMsVideoGroup(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("msvideogroup")), "https://mvg.jp/works/list/release", 3)
}

func TestLiveBeFree(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("befree")), "https://befreebe.com/", 3)
}

func TestLiveBeFreeGenre(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("befree")), "https://befreebe.com/works/list/genre/113", 3)
}

func TestLiveRookie(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("rookie")), "https://rookie-av.jp/", 3)
}

func TestLiveRookieGenre(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("rookie")), "https://rookie-av.jp/works/list/genre/114", 3)
}

func TestLiveNanpaJapan(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("nanpajapan")), "https://nanpa-japan.jp/", 3)
}

func TestLiveNanpaJapanGenre(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("nanpajapan")), "https://nanpa-japan.jp/works/list/genre/104", 3)
}

func TestLiveOpera(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("opera")), "https://av-opera.jp/", 3)
}

func TestLiveOperaGenre(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("opera")), "https://av-opera.jp/works/list/genre/133", 3)
}

func TestLiveMkoLabo(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("mkolabo")), "https://mko-labo.net/", 3)
}

func TestLiveMkoLaboGenre(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("mkolabo")), "https://mko-labo.net/works/list/genre/103", 3)
}

func TestLiveHajimekikaku(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("hajimekikaku")), "https://hajimekikaku.com/", 3)
}

func TestLiveVi(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("vi")), "https://v-av.com/", 3)
}

func TestLiveFairway(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("fairway")), "https://fairway-av.com/", 3)
}

func TestLiveMiman(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(findSite("miman")), "https://miman.jp/", 3)
}
