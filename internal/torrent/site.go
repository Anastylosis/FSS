package torrent

import (
	"net"
	"net/url"
	"strings"
)

// maxSites bounds the hosts kept from one torrent.
const maxSites = 64

// siteSet holds the sites of a torrent's tracker, without the rest of the links.
type siteSet map[string]bool

// read adds the sites of every link in the next value, at any depth.
func (s *siteSet) read(d *decoder) error {
	switch {
	case d.isString():
		b, err := d.str()
		if err != nil {
			return err
		}
		if *s == nil {
			*s = siteSet{}
		}
		for word := range strings.FieldsSeq(string(b[:min(len(b), 4096)])) {
			if site := siteOf(word); site != "" && len(*s) < maxSites {
				(*s)[site] = true
			}
		}
		return nil
	case d.isKind('l'):
		return d.list(func() error { return s.read(d) })
	}
	return d.skip()
}

func (s siteSet) has(link string) bool {
	site := siteOf(strings.TrimSpace(link))
	return site != "" && s[site]
}

// secondLevel are the labels that countries put before a site's own name.
var secondLevel = map[string]bool{"co": true, "com": true, "net": true, "org": true, "ac": true, "gov": true, "edu": true}

// siteOf returns the domain of a link without its subdomains, or an address as
// it is. Naming too wide a site only costs a cover.
func siteOf(link string) string {
	if strings.HasPrefix(link, "//") {
		link = "http:" + link
	} else if !strings.Contains(link, "://") {
		return ""
	}
	u, err := url.Parse(link)
	if err != nil {
		return ""
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if net.ParseIP(host) != nil {
		return host
	}
	labels := strings.Split(host, ".")
	n := 2
	if k := len(labels); k > 2 && len(labels[k-1]) == 2 && secondLevel[labels[k-2]] {
		n = 3
	}
	return strings.Join(labels[max(0, len(labels)-n):], ".")
}
