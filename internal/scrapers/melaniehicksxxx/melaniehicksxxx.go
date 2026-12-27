// Package melaniehicksxxx registers melaniehicksxxx.com, an Elevated X
// "updateItem" tour (see elxupdateutil) at the site root.
package melaniehicksxxx

import (
	"github.com/Anastylosis/FSS/internal/scrapers/elxupdateutil"
	"github.com/Anastylosis/FSS/scraper"
)

var site = elxupdateutil.SiteConfig{
	SiteID:     "melaniehicksxxx",
	Domain:     "melaniehicksxxx.com",
	StudioName: "Melanie Hicks XXX",
	BareHost:   true,
}

func init() { scraper.Register(elxupdateutil.New(site)) }
