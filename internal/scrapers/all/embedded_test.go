package all

import (
	"net/url"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

// embeddedForms puts a URL a scraper accepts into places where it is no longer
// the address that would be fetched.
func embeddedForms(accepted string) []string {
	u, err := url.Parse(accepted)
	if err != nil {
		return nil
	}
	rest := u.Host + u.RequestURI()
	// Split before the registered name: tour.site.com belongs to site.com, so
	// only a prefix of that name makes another site.
	labels := strings.Split(u.Hostname(), ".")
	n := min(2, len(labels))
	if len(labels) > 2 && len(labels[len(labels)-2]) <= 3 && len(labels[len(labels)-1]) == 2 {
		n = 3 // co.uk, com.br
	}
	sub := strings.Join(append(labels[:len(labels)-n:len(labels)-n], ""), ".")
	name := strings.Join(labels[len(labels)-n:], ".") + u.RequestURI()
	return []string{
		"https://other.example/?" + rest,
		"https://other.example/?u=" + accepted,
		"https://other.example/?u=" + url.QueryEscape(accepted),
		"https://other.example/#" + rest,
		"https://other.example/#" + accepted,
		"https://other.example/" + rest,
		"https://other.example/" + accepted,
		"https://" + u.Host + "@other.example" + u.RequestURI(),
		"https://" + u.Host + ":x@other.example" + u.RequestURI(),
		"https://" + u.Host + ":443@other.example" + u.RequestURI(),
		"https://" + u.Host + ".other.example" + u.RequestURI(),
		"https://" + sub + "other-" + name,
		"https://" + sub + "other" + name,
		"http://127.0.0.1/?" + rest,
		"http://127.0.0.1/" + rest,
	}
}

// A pattern that is not anchored to the scheme and the host also accepts a URL
// that only mentions the site, and the scrape then fetches whatever host that
// URL really names.
func TestRegistryRefusesItsURLsInsideOthers(t *testing.T) {
	checked := 0
	for _, s := range scraper.All() {
		for _, p := range s.Patterns() {
			urls, ok := selfURLs(p)
			if !ok {
				continue
			}
			for _, u := range urls {
				if !s.MatchesURL(u) {
					continue
				}
				checked++
				for _, e := range embeddedForms(u) {
					if s.MatchesURL(e) {
						t.Errorf("%s: MatchesURL(%q) is true, but that URL is not on the site", s.ID(), e)
					}
				}
			}
		}
	}
	if checked == 0 {
		t.Fatal("no pattern was checked")
	}
}
