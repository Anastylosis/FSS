// Package laceystarr scrapes laceystarr.com, which runs the same template as
// the Extreme Movie Pass sites. See docs/scrapers.md.
package laceystarr

import (
	"context"
	"fmt"
	"regexp"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/scrapers/extrememoviepassutil"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	siteID      = "laceystarr"
	defaultBase = "https://www.laceystarr.com"
)

var oldDVDRe = lazyre.New(`/granny/dvd-(\d+)\.php`)

// Scraper implements scraper.StudioScraper for laceystarr.com.
type Scraper struct {
	*extrememoviepassutil.Scraper
}

// New builds the Lacey Starr scraper.
func New() *Scraper { return newScraper(defaultBase) }

func newScraper(base string) *Scraper {
	return &Scraper{extrememoviepassutil.New(extrememoviepassutil.SiteConfig{
		ID:       siteID,
		SiteBase: base,
		Studio:   "Lacey Starr",
		Patterns: []string{
			"laceystarr.com",
			"laceystarr.com/videos",
			"laceystarr.com/models/{slug}",
			"laceystarr.com/dvds/{slug}",
			"laceystarr.com/granny/",
			"laceystarr.com/granny/updates.php",
			"laceystarr.com/granny/model-{slug}.php",
		},
		MatchRe: regexp.MustCompile(`^https?://(?:www\.)?laceystarr\.com(?:/|$)`),
		// The thumbnail kept the number the old tour's IDs came from.
		ThumbIDs: true,
	})}
}

func init() { scraper.Register(New()) }

var _ scraper.StudioScraper = (*Scraper)(nil)

func (s *Scraper) ListScenes(ctx context.Context, studioURL string, opts scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	if m := oldDVDRe.FindStringSubmatch(studioURL); m != nil {
		// The new DVD ids are numbered differently, so a guess would scrape
		// another DVD, and the site's own redirect loses which one it was.
		return nil, fmt.Errorf("%s: the site renumbered its DVDs and DVD %s cannot be looked up; use %s/dvds/{slug} from its DVD list instead", siteID, m[1], defaultBase)
	}
	return s.Scraper.ListScenes(ctx, studioURL, opts)
}
