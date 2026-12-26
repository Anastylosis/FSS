package sensationalvideo

import (
	"github.com/Anastylosis/FSS/internal/scrapers/masutil"
	"github.com/Anastylosis/FSS/scraper"
)

var sites = []masutil.SiteConfig{
	{SiteID: "plumperpass", StudioName: "Plumper Pass", Domain: "plumperpass.com", PageID: "584", Base: "https://www.plumperpass.com"},
	{SiteID: "bbwdreams", StudioName: "BBW Dreams", Domain: "bbwdreams.com", PageID: "788", Base: "https://www.bbwdreams.com"},
	{SiteID: "hotsexyplumpers", StudioName: "Hot Sexy Plumpers", Domain: "hotsexyplumpers.com", PageID: "786", Base: "https://www.hotsexyplumpers.com"},
	{SiteID: "bbwsgoneblack", StudioName: "BBWs Gone Black", Domain: "bbwsgoneblack.com", PageID: "787", Base: "https://www.bbwsgoneblack.com"},
	{SiteID: "bbwland", StudioName: "BBWLand", Domain: "bbwland.com", PageID: "809", Base: "https://www.bbwland.com"},
}

func init() {
	for _, cfg := range sites {
		scraper.Register(masutil.New(cfg))
	}
}
