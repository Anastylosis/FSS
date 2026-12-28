package empirestore

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"

	"github.com/Anastylosis/FSS/internal/scrapers/empirestoreutil"
	"github.com/Anastylosis/FSS/scraper"
)

type siteConfig struct {
	SiteID     string
	Domain     string
	StudioName string
	ListingURL string
}

var sites = []siteConfig{
	{"elegantangel", "elegantangel.com", "Elegant Angel", "/watch-newest-elegant-angel-clips-and-scenes.html"},
	{"vouyermedia", "vouyermedia.com", "Vouyer Media", "/watch-newest-vouyer-media-clips-and-scenes.html"},
	{"reaganfoxx", "reaganfoxx.com", "Reagan Foxx", "/scenes/673608/reagan-foxx-streaming-pornstar-videos.html"},
	{"jodiwest", "jodiwest.com", "Jodi West", "/watch-newest-jodi-west-clips-and-scenes.html"},
	{"justinslayer", "jsi.empirestores.co", "Justin Slayer International", "/shop-streaming-video-by-scene.html"},
	{"spungygunkfilms", "spungygunkfilms.empirestores.co", "Spungy Gunk Films", "/shop-streaming-video-by-scene.html"},
	{"dvsx", "dvsx.com", "DVSX", "/watch-streaming-video-by-scene.html?studio=21558&sort=released"},
	{"only3x", "only3x.com", "Only 3x", "/watch-newest-only-3x-clips-and-scenes.html"},
	{"thirdworldmedia", "thirdworldxxx.com", "Third World Media", "/watch-newest-clips-and-scenes.html"},
}

type siteScraper struct {
	es     *empirestoreutil.Scraper
	config siteConfig
	re     *regexp.Regexp
}

var _ scraper.StudioScraper = (*siteScraper)(nil)

func (s *siteScraper) ID() string         { return s.config.SiteID }
func (s *siteScraper) Patterns() []string { return []string{s.config.Domain + "/"} }
func (s *siteScraper) MatchesURL(u string) bool {
	return s.re.MatchString(u)
}

func (s *siteScraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	out := make(chan scraper.SceneResult)
	go s.es.Run(ctx, studioURL, opts, out)
	return out, nil
}

func newSiteScraper(cfg siteConfig) *siteScraper {
	es := empirestoreutil.New(empirestoreutil.SiteConfig{
		SiteID:     cfg.SiteID,
		Domain:     cfg.Domain,
		StudioName: cfg.StudioName,
		ListingURL: cfg.ListingURL,
	})
	// A closed store redirects to an unrelated site of the platform.
	es.Client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if scraper.HostMatches(via[0].URL.String(), cfg.Domain) && !scraper.HostMatches(req.URL.String(), cfg.Domain) {
			return fmt.Errorf("the store is gone: %s now redirects to %s", cfg.Domain, req.URL.Hostname())
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &siteScraper{
		es:     es,
		config: cfg,
		re:     regexp.MustCompile(`^https?://(?:www\.)?` + regexp.QuoteMeta(cfg.Domain) + `(?:/|$)`),
	}
}

func init() {
	for _, cfg := range sites {
		scraper.Register(newSiteScraper(cfg))
	}
}
