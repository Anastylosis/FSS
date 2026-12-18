package all

import (
	"regexp"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// testutil.CheckSiteTable pins a config table's contents, but it has to be wired
// into each package by hand and it can only read a table whose fields it can be
// handed. Most of the remaining tables are positional literals
// ({"brasilvr", "brasilvr.com", "BrasilVR"}) or rows built by a constructor, so
// there is nothing to hand it.
//
// The checks below go through the registry instead: they ask each *constructed*
// scraper what it claims, so a table's shape is irrelevant and every site is
// covered — including the ones no per-package test will ever reach. Fully
// offline; no scraper is run.

// schemeRe strips the scheme from patterns that include one.
var schemeRe = regexp.MustCompile(`^https?://`)

// Hyphens are established (the ~136 adultprime-* rows); nothing else is used.
var idRe = regexp.MustCompile(`^[a-z0-9-]+$`)

// IDs key the store filename, --site-delay lookups, and Scene.SiteID. An ID with
// a capital or a separator in it still works until something compares it to a
// slug or a config key, so the convention is pinned here.
func TestRegistryIDsAreWellFormed(t *testing.T) {
	seen := map[string]string{}
	for _, s := range scraper.All() {
		id := s.ID()
		switch {
		case id == "":
			t.Errorf("scraper with patterns %v has an empty ID", s.Patterns())
		case !idRe.MatchString(id):
			t.Errorf("%q: ID must be lowercase alphanumeric (it becomes a store filename and a config key)", id)
		}
		if prev, dup := seen[id]; dup {
			t.Errorf("duplicate ID %q (also claimed by a scraper matching %s) — the two would share one store file", id, prev)
			continue
		}
		if pats := s.Patterns(); len(pats) > 0 {
			seen[id] = pats[0]
		} else {
			seen[id] = "(no patterns)"
		}
	}
}

// Patterns are what `fss list-scrapers` prints, so they are the only way a user
// finds out a site is supported. A blank entry is the interesting case: where
// Patterns() derives its strings from another column, a broken derivation yields
// []string{""} — length 1, so a plain emptiness check passes while the listing
// prints a blank line.
func TestRegistryPatternsArePresent(t *testing.T) {
	for _, s := range scraper.All() {
		pats := s.Patterns()
		if len(pats) == 0 {
			t.Errorf("%s: no Patterns — invisible in `fss list-scrapers`", s.ID())
			continue
		}
		for i, p := range pats {
			if strings.TrimSpace(p) == "" {
				t.Errorf("%s: Patterns[%d] is blank", s.ID(), i)
			}
		}
	}
}

// bareHost normalises a display pattern for comparison against another.
func bareHost(p string) string {
	p = strings.TrimPrefix(strings.TrimPrefix(p, "https://"), "http://")
	p = strings.TrimPrefix(p, "www.")
	return strings.TrimSuffix(p, "/")
}

// Several util packages derive an extra pattern by concatenating a path onto
// SiteBase. SiteBase carries no trailing slash, so a path written without a
// leading one glues host to path: "example.comtag/{slug}",
// "www.example.comtour/models/{slug}.html". 34 sites across extrememoviepassutil
// and veutil shipped that way — the pattern is display-only, so nothing broke
// loudly; a user copying the advertised URL out of `fss list-scrapers` just gets
// nowhere. The scraper's own MatchesURL does not catch it either, since those
// MatchRe are unanchored prefixes and "smutbuttxxx\.com" happily matches
// "...comtour".
//
// The rule: where one pattern is a bare host and another starts with that host,
// the second must continue with a separator. Restricting the left side to a bare
// host is what keeps this sound — "rocket-inc.net/works" vs
// "rocket-inc.net/works_actress/{slug}" are two real paths, not a glued one.
func TestRegistryPatternsAreNotGlued(t *testing.T) {
	for _, s := range scraper.All() {
		pats := s.Patterns()
		for _, a := range pats {
			host := bareHost(a)
			if strings.ContainsAny(host, "/?, ") {
				continue
			}
			for _, b := range pats {
				bb := bareHost(b)
				if len(bb) <= len(host) || !strings.HasPrefix(bb, host) {
					continue
				}
				if c := bb[len(host)]; c == '/' || c == '?' || c == '&' || c == '#' {
					continue
				}
				t.Errorf("%s: pattern %q runs the host %q straight into a path — a missing "+
					"leading slash where SiteBase is concatenated with a path", s.ID(), b, a)
			}
		}
	}
}

// An over-broad MatchesURL is the worst failure mode in the registry and the
// least visible: scraper.ForURL returns the *first* match, so one regex that is
// too loose silently hijacks every site after it in registration order — the
// scrape appears to work and produces another studio's catalogue. That is the
// bronetwork bug (sub-studio URLs scraping the whole network), generalised.
//
// Each scraper is offered URLs that belong to nobody. A pattern that accepts
// them is unanchored or has a `.` where it needs `\.`.
func TestRegistryMatchesURLIsNotOverBroad(t *testing.T) {
	strangers := []string{
		"https://example.com/",
		"https://example.com/videos/1",
		"https://not-a-real-porn-site.invalid/model/jane",
		"https://google.com",
		"",
		"not a url at all",
	}
	for _, s := range scraper.All() {
		for _, u := range strangers {
			if s.MatchesURL(u) {
				t.Errorf("%s: MatchesURL(%q) is true — this regex will hijack other scrapers' URLs via ForURL", s.ID(), u)
			}
		}
	}
}

// advertisedHosts pulls the host out of each display pattern, skipping the ones
// that carry a placeholder token instead of a literal host.
func advertisedHosts(pats []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range pats {
		h := schemeRe.ReplaceAllString(strings.TrimSpace(p), "")
		if i := strings.IndexByte(h, '/'); i >= 0 {
			h = h[:i]
		}
		if h == "" || strings.ContainsAny(h, "{} \t") || seen[h] {
			continue
		}
		seen[h] = true
		out = append(out, h)
	}
	return out
}

// A host regex anchored at the start but not terminated is a prefix match, so
// "https://example.com.evil.invalid/" claims the scraper for example.com. The
// look-alike is built from each scraper's own host, which is why the stranger
// list above cannot find this. See CONTRIBUTING.md § "Host regexes".
func TestRegistryMatchesURLTerminatesTheHost(t *testing.T) {
	for _, s := range scraper.All() {
		for _, host := range advertisedHosts(s.Patterns()) {
			for _, u := range []string{
				"https://" + host + ".evil.invalid/",
				"https://" + host + ".evil.invalid/videos",
			} {
				if s.MatchesURL(u) {
					t.Errorf("%s: MatchesURL(%q) is true — the host regex is not terminated; "+
						"append (?:/|$) so %q cannot be extended", s.ID(), u, host)
				}
			}
		}
	}
}

// fillPlaceholders substitutes each {token} with a value shaped like what the
// token names. A bare number is right for ids, but a slug slot may need to
// start with a letter and a language slot needs a language code, so several
// fills are tried and one accepted URL is enough.
func fillPlaceholders(p string) []string {
	named := placeholderRe.ReplaceAllStringFunc(p, func(tok string) string {
		n := strings.ToLower(tok)
		switch {
		case n == "{n}", strings.Contains(n, "id"), strings.Contains(n, "page"):
			return "1"
		case strings.Contains(n, "lang"):
			return "en"
		case strings.Contains(n, "year"):
			return "2024"
		case strings.Contains(n, "month"), strings.Contains(n, "day"):
			return "01"
		}
		return "abc"
	})
	out := []string{named}
	for _, fill := range []string{"1", "abc"} {
		out = append(out, placeholderRe.ReplaceAllString(p, fill))
	}
	return out
}

// selfURLs turns an advertised pattern into concrete URLs to offer MatchesURL.
// ok is false for prose notes and patterns with no host.
func selfURLs(p string) (urls []string, ok bool) {
	p = strings.TrimSpace(p)
	if p == "" || strings.Contains(p, " ") {
		return nil, false
	}
	p = schemeRe.ReplaceAllString(p, "")
	if !strings.Contains(p, ".") {
		return nil, false
	}
	for _, cand := range fillPlaceholders(p) {
		for _, c := range []string{cand, strings.TrimSuffix(cand, "/")} {
			urls = append(urls, "https://"+c, "https://www."+c, "http://"+c)
		}
	}
	return urls, true
}

// selfMatchExceptions are advertised patterns their own scraper's MatchesURL
// legitimately rejects, keyed "id pattern". Gamma rows that carry their own
// match regex are not listed: see TestRegistryAcceptsItsOwnPatterns.
var selfMatchExceptions = map[string]string{
	"8teenboy helixstudios.com/8teenboy-porn-videos.html":   "listing path on the main Helix host; the row only matches its own brand domain, so ForURL routes this to helixstudios",
	"spankthis helixstudios.com/spankthis-porn-videos.html": "listing path on the main Helix host; the row only matches its own brand domain, so ForURL routes this to helixstudios",
	"cumfortune cumfortune.com/Promos/AAA_GIRLS/{model}":    "the regex requires a .htm/.html suffix the display pattern omits",
	"topwebmodels tour.topwebmodels.com":                    "four rows share one tour host; each regex needs its own sites/<slug> path",
	"twmclassics tour.topwebmodels.com":                     "four rows share one tour host; each regex needs its own sites/<slug> path",
	"twminterviews tour.topwebmodels.com":                   "four rows share one tour host; each regex needs its own sites/<slug> path",
	"twmpornvault tour.topwebmodels.com":                    "four rows share one tour host; each regex needs its own sites/<slug> path",
}

// selfMatchHostExceptions covers every pattern on a host, keyed "id host".
var selfMatchHostExceptions = map[string]string{
	"lustygrandmas 21sextreme.com":       "Gamma row with its own channel regex; no row claims the parent host, so its performer/series/studio URLs have no scraper",
	"oldyounglesbianlove 21sextreme.com": "Gamma row with its own channel regex; no row claims the parent host, so its performer/series/studio URLs have no scraper",
	"21naturals 21naturals.com":          "row regex matches only the home page, so the performer/series/studio patterns it advertises are claimed by nobody",
	"21eroticanal 21naturals.com":        "parent-host patterns beyond the home page are claimed by nobody (the 21naturals row regex matches only the home page)",
	"21footart 21naturals.com":           "parent-host patterns beyond the home page are claimed by nobody (the 21naturals row regex matches only the home page)",
}

// A scraper must accept the URLs it advertises: a pattern listed in
// `fss list-scrapers` that MatchesURL rejects sends the user to "no scraper
// found for URL" for a site the tool does support.
//
// This differs from TestEveryPatternMatchesItself, which asks the pattern
// matcher (URLLooksUnhandled, the `fss scrape` warning) and skips placeholder
// patterns and bare hosts; this one asks MatchesURL, the dispatcher, for every
// pattern including placeholders and host-only rows.
//
// Rows that implement scraper.URLRecognizer (Gamma rows with their own match
// regex) advertise the parent network host, which belongs to the network row
// and not to them. For those the rule is that another registered scraper
// accepts the URL, so the pattern still routes somewhere.
func TestRegistryAcceptsItsOwnPatterns(t *testing.T) {
	used := map[string]bool{}
	var checked int
	for _, s := range scraper.All() {
		// Config-driven: with a local stashbox instance its patterns carry {id}
		// but MatchesURL needs a UUID, so the result depends on the ambient config.
		if s.ID() == "stashbox" {
			continue
		}
		_, recognizer := s.(scraper.URLRecognizer)
		for _, p := range s.Patterns() {
			urls, ok := selfURLs(p)
			if !ok {
				continue
			}
			var hit string
			for _, u := range urls {
				if s.MatchesURL(u) {
					hit = u
					break
				}
			}
			checked++
			if hit != "" {
				continue
			}
			key := s.ID() + " " + p
			if _, ok := selfMatchExceptions[key]; ok {
				used[key] = true
				continue
			}
			hostKey := s.ID() + " " + advertisedHostOf(p)
			if _, ok := selfMatchHostExceptions[hostKey]; ok {
				used[hostKey] = true
				continue
			}
			if recognizer && claimedByAnother(s, urls) {
				continue
			}
			t.Errorf("%s: advertised pattern %q is not accepted by its own MatchesURL", s.ID(), p)
		}
	}
	for _, m := range []map[string]string{selfMatchExceptions, selfMatchHostExceptions} {
		for k := range m {
			if !used[k] {
				t.Errorf("stale exception %q: the pattern now matches (or is gone); remove it", k)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no patterns were exercised — the derivation is broken, not the scrapers")
	}
}

func advertisedHostOf(p string) string {
	h := schemeRe.ReplaceAllString(strings.TrimSpace(p), "")
	if i := strings.IndexByte(h, '/'); i >= 0 {
		h = h[:i]
	}
	return h
}

func claimedByAnother(self scraper.StudioScraper, urls []string) bool {
	for _, o := range scraper.All() {
		if o.ID() == self.ID() {
			continue
		}
		for _, u := range urls {
			if o.MatchesURL(u) {
				return true
			}
		}
	}
	return false
}

// ForURL returns the first match, so a URL two scrapers accept is decided by
// import order. Every self-matching advertised URL must have exactly one owner
// unless the overlap is listed here, keyed "id other-id".
var ambiguousOwners = map[string]string{
	"masqulin thebronetwork":      "sub-studio rows are registered ahead of the network catch-all within bronetwork; that order is documented and load-bearing",
	"menofmontreal thebronetwork": "sub-studio rows are registered ahead of the network catch-all within bronetwork; that order is documented and load-bearing",
	"sindrive tainster":           "import order decides today",
	"tainster sindrive":           "import order decides today",
}

func TestRegistryAdvertisedURLsHaveOneOwner(t *testing.T) {
	used := map[string]bool{}
	for _, s := range scraper.All() {
		for _, p := range s.Patterns() {
			urls, ok := selfURLs(p)
			if !ok {
				continue
			}
			var u string
			for _, c := range urls {
				if s.MatchesURL(c) {
					u = c
					break
				}
			}
			if u == "" {
				continue
			}
			for _, o := range scraper.All() {
				if o.ID() == s.ID() || !o.MatchesURL(u) {
					continue
				}
				key := s.ID() + " " + o.ID()
				if _, ok := ambiguousOwners[key]; ok {
					used[key] = true
					continue
				}
				t.Errorf("%s: advertised %q (%s) is also claimed by %s", s.ID(), p, u, o.ID())
			}
		}
	}
	for k := range ambiguousOwners {
		if !used[k] {
			t.Errorf("stale exception %q: the overlap is gone; remove it", k)
		}
	}
}
