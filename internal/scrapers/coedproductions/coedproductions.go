// Package coedproductions registers the Coed Productions network sites (a
// NATS "updateItem" tour and, since December 2026, its JSON-backed rebuild). See coedutil.
package coedproductions

import (
	"regexp"

	"github.com/Anastylosis/FSS/internal/scrapers/coedutil"
	"github.com/Anastylosis/FSS/scraper"
)

var sites = []coedutil.SiteConfig{
	{
		ID:       "nebraskacoeds",
		Studio:   "Nebraska Coeds",
		SiteBase: "https://tour.nebraskacoeds.com",
		Patterns: []string{"nebraskacoeds.com", "tour.nebraskacoeds.com/categories/updates_{N}_d.html"},
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.|tour\.)?nebraskacoeds\.com(?:/|$)`),
	},
	{
		ID:        "misspussycat",
		Studio:    "Miss Pussycat",
		SiteBase:  "https://tour.misspussycat.com",
		Patterns:  []string{"misspussycat.com", "tour.misspussycat.com/catalog"},
		MatchRe:   regexp.MustCompile(`^https?://(?:www\.|tour\.)?misspussycat\.com(?:/|$)`),
		Catalog:   true,
		ScenePath: "/content/",
	},
	{
		ID:       "afterhoursexposed",
		Studio:   "After Hours Exposed",
		SiteBase: "https://tour.afterhoursexposed.com",
		Patterns: []string{"afterhoursexposed.com", "tour.afterhoursexposed.com/catalog"},
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.|tour\.)?afterhoursexposed\.com(?:/|$)`),
		Catalog:  true,
	},
	{
		ID:       "eurocoeds",
		Studio:   "Euro Coeds",
		SiteBase: "https://tour.eurocoeds.com",
		Patterns: []string{"eurocoeds.com", "tour.eurocoeds.com/catalog"},
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.|tour\.)?eurocoeds\.com(?:/|$)`),
		Catalog:  true,
		Credits:  true,
	},
	{
		ID:       "southbeachcoeds",
		Studio:   "South Beach Coeds",
		SiteBase: "https://tour.southbeachcoeds.com",
		Patterns: []string{"southbeachcoeds.com", "tour.southbeachcoeds.com/catalog"},
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.|tour\.)?southbeachcoeds\.com(?:/|$)`),
		Catalog:  true,
	},
}

func init() {
	for _, cfg := range sites {
		scraper.Register(coedutil.New(cfg))
	}
}
