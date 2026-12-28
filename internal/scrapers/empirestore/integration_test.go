//go:build integration

package empirestore

import (
	"testing"

	"github.com/Anastylosis/FSS/internal/scrapers/testutil"
)

func TestLiveElegantAngel(t *testing.T) {
	const u = "https://www.elegantangel.com/watch-newest-elegant-angel-clips-and-scenes.html"
	testutil.SkipIfPlaceholder(t, u)
	cfg := siteConfig{"elegantangel", "elegantangel.com", "Elegant Angel", "/watch-newest-elegant-angel-clips-and-scenes.html"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), u, 2)
}

func TestLiveVouyerMedia(t *testing.T) {
	const u = "https://vouyermedia.com/watch-newest-vouyer-media-clips-and-scenes.html"
	testutil.SkipIfPlaceholder(t, u)
	cfg := siteConfig{"vouyermedia", "vouyermedia.com", "Vouyer Media", "/watch-newest-vouyer-media-clips-and-scenes.html"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), u, 2)
}

func TestLiveReaganFoxx(t *testing.T) {
	const u = "https://www.reaganfoxx.com/scenes/673608/reagan-foxx-streaming-pornstar-videos.html"
	testutil.SkipIfPlaceholder(t, u)
	cfg := siteConfig{"reaganfoxx", "reaganfoxx.com", "Reagan Foxx", "/scenes/673608/reagan-foxx-streaming-pornstar-videos.html"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), u, 2)
}

func TestLiveJodiWest(t *testing.T) {
	const u = "https://jodiwest.com/watch-newest-jodi-west-clips-and-scenes.html"
	testutil.SkipIfPlaceholder(t, u)
	cfg := siteConfig{"jodiwest", "jodiwest.com", "Jodi West", "/watch-newest-jodi-west-clips-and-scenes.html"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), u, 2)
}

func TestLiveDVSX(t *testing.T) {
	const u = "https://www.dvsx.com/watch-streaming-video-by-scene.html?studio=21558"
	testutil.SkipIfPlaceholder(t, u)
	cfg := siteConfig{"dvsx", "dvsx.com", "DVSX", "/watch-streaming-video-by-scene.html?studio=21558"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), u, 3)
}

func TestLiveDVSXStudioPage(t *testing.T) {
	const u = "https://www.dvsx.com/21558/studio/dvsx-studios.html"
	testutil.SkipIfPlaceholder(t, u)
	cfg := siteConfig{"dvsx", "dvsx.com", "DVSX", "/watch-streaming-video-by-scene.html?studio=21558"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), u, 2)
}

func TestLiveThirdWorldMedia(t *testing.T) {
	cfg := siteConfig{"thirdworldmedia", "thirdworldxxx.com", "Third World Media", "/watch-newest-clips-and-scenes.html"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), "https://www.thirdworldxxx.com/", 3)
}

func TestLiveOnly3x(t *testing.T) {
	cfg := siteConfig{"only3x", "only3x.com", "Only 3x", "/watch-newest-only-3x-clips-and-scenes.html"}
	testutil.RunLiveScrape(t, newSiteScraper(cfg), "https://only3x.com/", 3)
}
