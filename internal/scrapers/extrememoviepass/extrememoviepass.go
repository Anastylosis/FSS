// Package extrememoviepass registers scrapers for the Extreme Movie Pass
// affiliate network, now run as VidzFlix — 20 sister sites. Parser logic lives
// in extrememoviepassutil. extrememoviepass.com itself is a portal and not
// covered; goldwinpass.com has its own package.
package extrememoviepass

import (
	"regexp"

	"github.com/Anastylosis/FSS/internal/scrapers/extrememoviepassutil"
	"github.com/Anastylosis/FSS/scraper"
)

const vidzflix = "https://vidzflix.com"

// tourPatterns lists the current URL forms and the old tour's, which users
// have stored.
func tourPatterns(domain string) []string {
	return []string{
		domain,
		domain + "/videos",
		domain + "/models/{slug}",
		domain + "/tour/",
		"www." + domain + "/tour/models/{slug}.html",
	}
}

var sites = []extrememoviepassutil.SiteConfig{
	{
		ID:       "amateur18",
		SiteBase: "https://www.amateur18.tv",
		Studio:   "Amateur 18",
		Patterns: tourPatterns("amateur18.tv"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?amateur18\.tv(?:/|$)`),
	},
	{
		ID:       "bigbreasttv",
		SiteBase: "https://www.bigbreast.tv",
		Studio:   "Big Breast TV",
		Patterns: tourPatterns("bigbreast.tv"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?bigbreast\.tv(?:/|$)`),
	},
	{
		ID:       "bosslesson",
		SiteBase: "https://www.bosslesson.com",
		Studio:   "Boss Lesson",
		Patterns: tourPatterns("bosslesson.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?bosslesson\.com(?:/|$)`),
	},
	{
		ID:       "brazilpartyorgy",
		SiteBase: "https://www.brazilpartyorgy.com",
		Studio:   "Brazil Party Orgy",
		Patterns: tourPatterns("brazilpartyorgy.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?brazilpartyorgy\.com(?:/|$)`),
	},
	{
		ID:       "bukkakeorgy",
		SiteBase: "https://www.bukkakeorgy.com",
		Studio:   "Bukkake Orgy",
		Patterns: tourPatterns("bukkakeorgy.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?bukkakeorgy\.com(?:/|$)`),
	},
	{
		ID:       "flexidolls",
		SiteBase: "https://www.flexidolls.com",
		Studio:   "Flexi Dolls",
		Patterns: tourPatterns("flexidolls.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?flexidolls\.com(?:/|$)`),
	},
	{
		ID:       "fuckthosemoms",
		SiteBase: "https://www.fuckthosemoms.com",
		Studio:   "Fuck Those Moms",
		Patterns: tourPatterns("fuckthosemoms.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?fuckthosemoms\.com(?:/|$)`),
	},
	{
		ID:       "grannyguide",
		SiteBase: "https://www.grannyguide.com",
		Studio:   "Granny Guide",
		Patterns: tourPatterns("grannyguide.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?grannyguide\.com(?:/|$)`),
	},
	{
		ID:       "mountainfuckfest",
		SiteBase: "https://www.mountainfuckfest.com",
		Studio:   "Mountain Fuck Fest",
		Patterns: tourPatterns("mountainfuckfest.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?mountainfuckfest\.com(?:/|$)`),
	},
	{
		ID:       "mybangvan",
		SiteBase: "https://www.mybangvan.com",
		Studio:   "MyBangVan",
		Patterns: tourPatterns("mybangvan.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?mybangvan\.com(?:/|$)`),
	},
	{
		ID:       "pornonstage",
		SiteBase: "https://www.pornonstage.com",
		Studio:   "Porn On Stage",
		Patterns: tourPatterns("pornonstage.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?pornonstage\.com(?:/|$)`),
		// Closed in 2026: the domain only points at VidzFlix, which lists its scenes.
		Hub: vidzflix,
	},
	{
		ID:       "realgangbangs",
		SiteBase: "https://www.realgangbangs.com",
		Studio:   "Real Gang Bang",
		Patterns: tourPatterns("realgangbangs.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?realgangbangs\.com(?:/|$)`),
	},
	{
		ID:       "scandalonstage",
		SiteBase: "https://www.scandalonstage.com",
		Studio:   "Scandal On Stage",
		Patterns: tourPatterns("scandalonstage.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?scandalonstage\.com(?:/|$)`),
		// Closed in 2026: the domain only points at VidzFlix, which lists its scenes.
		Hub: vidzflix,
	},
	{
		ID:       "sexflexvideo",
		SiteBase: "https://www.sexflexvideo.com",
		Studio:   "Sex Flex Video",
		Patterns: tourPatterns("sexflexvideo.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?sexflexvideo\.com(?:/|$)`),
	},
	{
		ID:       "sexycuckold",
		SiteBase: "https://www.sexycuckold.com",
		Studio:   "SexyCuckold",
		Patterns: tourPatterns("sexycuckold.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?sexycuckold\.com(?:/|$)`),
	},
	{
		ID:       "smutbuttxxx",
		SiteBase: "http://www.smutbuttxxx.com",
		Studio:   "SmutButtXXX",
		Patterns: []string{"smutbuttxxx.com", "smutbuttxxx.com/tour/", "www.smutbuttxxx.com/tour/models/{slug}.html"},
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?smutbuttxxx\.com(?:/|$)`),
		OldTour:  true,
	},
	{
		ID:       "slipperymassage",
		SiteBase: "https://www.slipperymassage.com",
		Studio:   "Slippery Massage",
		Patterns: tourPatterns("slipperymassage.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?slipperymassage\.com(?:/|$)`),
	},
	{
		ID:       "spandexporn",
		SiteBase: "https://www.spandexporn.com",
		Studio:   "Spandex Porn",
		Patterns: tourPatterns("spandexporn.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?spandexporn\.com(?:/|$)`),
	},
	{
		ID:       "virtualxporn",
		SiteBase: "https://www.virtualxporn.com",
		Studio:   "Virtual X Porn",
		Patterns: tourPatterns("virtualxporn.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?virtualxporn\.com(?:/|$)`),
	},
	{
		ID:       "voyeurpapy",
		SiteBase: "https://www.voyeurpapy.com",
		Studio:   "Voyeur Papy",
		Patterns: tourPatterns("voyeurpapy.com"),
		MatchRe:  regexp.MustCompile(`^https?://(?:www\.)?voyeurpapy\.com(?:/|$)`),
	},
}

func init() {
	for _, cfg := range sites {
		scraper.Register(extrememoviepassutil.New(cfg))
	}
}
