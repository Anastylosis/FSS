//go:build integration

package aylo

import (
	"fmt"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/ayloutil"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func newTestScraper(cfg siteConfig) *siteScraper {
	allDomains := append([]string{cfg.Domain}, cfg.AltDomains...)
	var reparts []string
	for _, d := range allDomains {
		reparts = append(reparts, strings.ReplaceAll(d, ".", `\.`))
	}
	re := lazyre.New(fmt.Sprintf(`^https?://(?:www\.)?(?:%s)`, strings.Join(reparts, "|")))

	ayloCfg := ayloutil.SiteConfig{
		SiteID:     cfg.SiteID,
		SiteBase:   "https://www." + cfg.Domain,
		StudioName: cfg.StudioName,
		ScenePath:  cfg.ScenePath,
	}

	return &siteScraper{
		aylo:    ayloutil.New(ayloCfg),
		config:  cfg,
		matchRe: re,
	}
}

// siteByID keeps these independent of the table's order, which changes
// whenever a site is added — an index-based lookup silently pointed
// TestLiveRealityKings at a different scraper the moment one was.
func siteByID(t *testing.T, id string) siteConfig {
	t.Helper()
	for _, c := range sites {
		if c.SiteID == id {
			return c
		}
	}
	t.Fatalf("no site %q", id)
	return siteConfig{}
}

func TestLiveBabes(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(siteByID(t, "babes")), "https://www.babes.com/", 2)
}

func TestLiveBrazzers(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(siteByID(t, "brazzers")), "https://www.brazzers.com/", 2)
}

func TestLiveRealityKings(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(siteByID(t, "realitykings")), "https://www.realitykings.com/", 2)
}

func TestLiveSexyHub(t *testing.T) {
	for _, id := range []string{"danejones", "lesbea", "fitnessrooms", "massagerooms", "sexyhub"} {
		id := id
		t.Run(id, func(t *testing.T) {
			var cfg siteConfig
			for _, c := range sites {
				if c.SiteID == id {
					cfg = c
					break
				}
			}
			testutil.RunLiveScrape(t, newTestScraper(cfg), "https://www."+cfg.Domain+"/", 2)
		})
	}
}

func TestLiveGayWire(t *testing.T) {
	for _, id := range []string{
		"gaywire", "baitbus", "outinpublic", "hazehim", "itsgonnahurt", "thughunter",
		"ungloryhole", "gaypatrol", "gaypawn", "grabass", "guyselector", "sausageparty", "bigdaddy",
	} {
		id := id
		t.Run(id, func(t *testing.T) {
			var cfg siteConfig
			for _, c := range sites {
				if c.SiteID == id {
					cfg = c
					break
				}
			}
			testutil.RunLiveScrape(t, newTestScraper(cfg), "https://www."+cfg.Domain+"/", 2)
		})
	}
}

func TestLiveVOYR(t *testing.T) {
	var cfg siteConfig
	for _, c := range sites {
		if c.SiteID == "voyr" {
			cfg = c
		}
	}
	testutil.RunLiveScrape(t, newTestScraper(cfg), "https://www.voyr.com/", 2)
}

// Deviante's five StashDB studios are sub-brands of one Aylo site, reached as
// series on the same catalogue.
func TestLiveDeviante(t *testing.T) {
	testutil.RunLiveScrape(t, newTestScraper(siteByID(t, "deviante")), "https://www.deviante.com/", 3)
}

// Culioneros' ten StashDB brands are collections on its own instance, reached
// by id or by /sites/{slug}.
func TestLiveCulioneros(t *testing.T) {
	s := newTestScraper(siteByID(t, "culioneros"))
	for name, u := range map[string]string{
		"all":          "https://culioneros.com/",
		"collectionID": "https://culioneros.com/site/115961/sexo-en-publico",
		"slug":         "https://culioneros.com/sites/mi-primer-porno",
		"slugLast":     "https://culioneros.com/sites/cuchi-mami",
	} {
		t.Run(name, func(t *testing.T) {
			testutil.RunLiveScrape(t, s, u, 3)
		})
	}
}

// Reality Thugs is collection 149 on the Black Male Me instance
// (realitythugs.com redirects there).
func TestLiveBlackMaleMe(t *testing.T) {
	s := newTestScraper(siteByID(t, "blackmaleme"))
	for name, u := range map[string]string{
		"all":          "https://www.blackmaleme.com/",
		"collectionID": "https://www.blackmaleme.com/site/149/reality-thugs",
		"slug":         "https://www.blackmaleme.com/sites/reality-thugs",
	} {
		t.Run(name, func(t *testing.T) {
			testutil.RunLiveScrape(t, s, u, 3)
		})
	}
}
