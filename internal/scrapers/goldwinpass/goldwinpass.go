// Package goldwinpass scrapes goldwinpass.com, an Extreme Movie Pass sister
// site. Its own Elevated X tour is gone; it now runs the network's shared
// template, so everything is in extrememoviepassutil.
package goldwinpass

import (
	"regexp"

	"github.com/Anastylosis/FSS/internal/scrapers/extrememoviepassutil"
	"github.com/Anastylosis/FSS/scraper"
)

const defaultBase = "https://www.goldwinpass.com"

// New builds the GoldwinPass scraper.
func New() *extrememoviepassutil.Scraper { return newScraper(defaultBase) }

func newScraper(base string) *extrememoviepassutil.Scraper {
	return extrememoviepassutil.New(extrememoviepassutil.SiteConfig{
		ID:       "goldwinpass",
		SiteBase: base,
		Studio:   "GoldwinPass",
		Patterns: []string{
			"goldwinpass.com",
			"goldwinpass.com/videos",
			"goldwinpass.com/models/{slug}",
			"goldwinpass.com/tour/",
			"goldwinpass.com/tour/updates/page_{N}.html",
		},
		MatchRe: regexp.MustCompile(`^https?://(?:www\.)?goldwinpass\.com(?:/|$)`),
	})
}

func init() { scraper.Register(New()) }
