package modelcentro

import (
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

func TestSiteCount(t *testing.T) {
	if len(sites) != 78 {
		t.Errorf("expected 78 sites, got %d", len(sites))
	}
}

func TestScraperInterface(t *testing.T) {
	for _, cfg := range sites {
		s := &siteScraper{}
		var _ scraper.StudioScraper = s
		_ = cfg
	}
}

func TestUniqueSiteIDs(t *testing.T) {
	seen := map[string]bool{}
	for _, cfg := range sites {
		if seen[cfg.SiteID] {
			t.Errorf("duplicate SiteID: %s", cfg.SiteID)
		}
		seen[cfg.SiteID] = true
	}
}

func TestMatchesURL(t *testing.T) {
	cases := []struct {
		name   string
		siteID string
		url    string
		want   bool
	}{
		{"base URL", "thejerkygirls", "https://thejerkygirls.com", true},
		{"videos page", "thejerkygirls", "https://thejerkygirls.com/videos", true},
		{"videos trailing slash", "thejerkygirls", "https://thejerkygirls.com/videos/", true},
		{"www prefix", "mugurporn", "https://www.mugurporn.com/videos", true},
		{"moved domain", "mugurporn", "https://mugursworld.com/videos", true},
		{"with query", "thiccvision", "https://thiccvision.com/videos?page=2", true},
		{"scene page no match", "thejerkygirls", "https://thejerkygirls.com/scene/123/slug", false},
		{"wrong domain", "thejerkygirls", "https://example.com/videos", false},
		{".tv domain", "ricporter", "https://ricporter.tv/videos", true},
		{"www kinkyrubberworld", "kinkyrubberworld", "https://www.kinkyrubberworld.com/videos", true},
		{"kinkyrubberworld base", "kinkyrubberworld", "https://kinkyrubberworld.com", true},
		// naughtylada.com is a live redirect to the hyphenated domain, so both
		// must resolve to the same scraper.
		{"naughtylada canonical", "naughtylada", "https://naughty-lada.com/videos", true},
		{"naughtylada alias", "naughtylada", "https://naughtylada.com", true},
		{"naughtylada alias videos", "naughtylada", "https://www.naughtylada.com/videos/", true},
		{"annaclaireclouds base", "annaclaireclouds", "https://annaclaireclouds.site", true},
		{"annaclaireclouds www videos", "annaclaireclouds", "https://www.annaclaireclouds.site/videos", true},
		{"jerkoffwithme base", "jerkoffwithme", "https://jerkoffwithme.com", true},
		{"jerkoffwithme www videos", "jerkoffwithme", "https://www.jerkoffwithme.com/videos", true},
		{"getyourkneesdirty base", "getyourkneesdirty", "https://getyourkneesdirty.com", true},
		{"getyourkneesdirty www videos", "getyourkneesdirty", "https://www.getyourkneesdirty.com/videos", true},
		{"mollypills base", "mollypills", "https://www.puremolly.com", true},
		{"mollypills videos", "mollypills", "https://puremolly.com/videos", true},
		{"chriscardioxxx base", "chriscardioxxx", "https://www.chriscardioxxx.com", true},
		{"chriscardioxxx videos", "chriscardioxxx", "https://chriscardioxxx.com/videos", true},
		{"vinaskyxxx base", "vinaskyxxx", "https://www.vinaskyxxx.com", true},
		{"vinaskyxxx videos", "vinaskyxxx", "https://vinaskyxxx.com/videos", true},
		{"arinnacum base", "arinnacum", "https://www.arinna-cum.com", true},
		{"arinnacum videos", "arinnacum", "https://arinna-cum.com/videos", true},
		{"alias is not a wildcard", "naughtylada", "https://naughty-lada.org", false},
		{"lilcandy base", "lilcandy", "https://www.lilcandy.com", true},
		{"lilcandy videos", "lilcandy", "https://lilcandy.com/videos", true},
		{"lonelymeow base", "lonelymeow", "https://www.lonelymeow.com", true},
		{"lonelymeow videos", "lonelymeow", "https://lonelymeow.com/videos", true},
		{"fallinlovia base", "fallinlovia", "https://www.fallinlovia.com", true},
		{"fallinlovia videos", "fallinlovia", "https://fallinlovia.com/videos", true},
		{"candymay base", "candymay", "https://www.candymay.com", true},
		{"candymay videos", "candymay", "https://candymay.com/videos", true},
		{"psychohenessy base", "psychohenessy", "https://www.psychohenessy.com", true},
		{"psychohenessy videos", "psychohenessy", "https://psychohenessy.com/videos", true},
	}

	lookup := map[string]*siteScraper{}
	for _, cfg := range sites {
		lookup[cfg.SiteID] = &siteScraper{matchRe: matchReFor(cfg)}
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s, ok := lookup[c.siteID]
			if !ok {
				t.Fatalf("site %q not found", c.siteID)
			}
			if got := s.MatchesURL(c.url); got != c.want {
				t.Errorf("MatchesURL(%q) = %v, want %v", c.url, got, c.want)
			}
		})
	}
}
