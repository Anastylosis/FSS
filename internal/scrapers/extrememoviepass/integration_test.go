//go:build integration

package extrememoviepass

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/extrememoviepassutil"
	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

// Sites on the shared template, one closed site read from VidzFlix (Porn On
// Stage) and the one still on the old tour (SmutButtXXX).

func TestLiveSexyCuckold(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "sexycuckold")), "https://www.sexycuckold.com/tour/", 3)
}

func TestLiveSlipperyMassage(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "slipperymassage")), "https://www.slipperymassage.com/tour/", 3)
}

func TestLiveFlexiDolls(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "flexidolls")), "https://www.flexidolls.com/tour/", 3)
}

func TestLiveAmateur18(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "amateur18")), "https://www.amateur18.tv/tour/", 3)
}

func TestLivePornOnStage(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "pornonstage")), "https://www.pornonstage.com/tour/", 2)
}

func TestLiveSmutButtXXX(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "smutbuttxxx")), "https://www.smutbuttxxx.com/tour/", 3)
}

func TestLiveSexyCuckoldModelPage(t *testing.T) {
	testutil.RunLiveScrape(t, extrememoviepassutil.New(siteByID(t, "sexycuckold")), "https://www.sexycuckold.com/tour/models/Asya-Murkovski.html", 2)
}

func siteByID(t *testing.T, id string) extrememoviepassutil.SiteConfig {
	t.Helper()
	for _, s := range sites {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("site %q not found in extrememoviepass sites table", id)
	return extrememoviepassutil.SiteConfig{}
}
