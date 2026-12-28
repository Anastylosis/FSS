// Package melaniehicksfetish registers melaniehicksfetish.com, an Elevated X
// "updateItem" tour (see elxupdateutil) at the site root, with model pages.
package melaniehicksfetish

import (
	"github.com/Anastylosis/FSS/internal/scrapers/elxupdateutil"
	"github.com/Anastylosis/FSS/scraper"
)

var site = elxupdateutil.SiteConfig{
	SiteID:     "melaniehicksfetish",
	Domain:     "melaniehicksfetish.com",
	StudioName: "Melanie Hicks Fetish",
	ModelPages: true,
}

func init() { scraper.Register(elxupdateutil.New(site)) }
