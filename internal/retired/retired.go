// Package retired names the sites fss used to scrape, so a URL for one can
// say so instead of reading as never supported. The table in sites.go is
// generated from the struck-through rows of docs/scrapers.md.
package retired

import "github.com/Anastylosis/FSS/scraper"

// Site is one retired scraper row.
type Site struct {
	Name   string
	Date   string
	Reason string
	Hosts  []string
}

// Lookup returns the retired site whose host the URL is on. Callers ask only
// after no live scraper claimed the URL.
func Lookup(rawURL string) (Site, bool) {
	for _, s := range sites {
		if scraper.HostMatches(rawURL, s.Hosts...) {
			return s, true
		}
	}
	return Site{}, false
}
