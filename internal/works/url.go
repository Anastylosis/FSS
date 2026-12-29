package works

import (
	"html"
	"net/url"
	"slices"
	"strings"
)

const maxSegments = 16

type parsedURL struct {
	host     string
	segments []string
	query    string
	values   url.Values
}

// parseURL reads a page's address without what may differ between two links to
// it: scheme, www, case, the slash at the end and tracking parameters.
func parseURL(raw string) (parsedURL, bool) {
	raw = strings.TrimSpace(html.UnescapeString(raw))
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return parsedURL{}, false
	}
	p := parsedURL{host: strings.TrimPrefix(strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."), "m.")}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		p.host += ":" + port
	}
	for s := range strings.SplitSeq(strings.ToLower(u.Path), "/") {
		if s != "" {
			p.segments = append(p.segments, s)
		}
	}
	p.values = u.Query()
	for k := range p.values {
		if l := strings.ToLower(k); strings.HasPrefix(l, "utm_") || l == "ref" || l == "fbclid" || l == "gclid" || strings.HasPrefix(l, "aff") {
			delete(p.values, k)
		}
	}
	p.query = strings.ToLower(p.values.Encode())
	return p, true
}

func (p parsedURL) key() string {
	k := p.host + "/" + strings.Join(p.segments, "/")
	if p.query != "" {
		k += "?" + p.query
	}
	return k
}

// URLKey is the same for two spellings of one address, and "" for something
// that is no address.
func URLKey(raw string) string {
	p, ok := parseURL(raw)
	if !ok {
		return ""
	}
	return p.key()
}

// IsMainPage reports an address that is a site and nothing on it.
func IsMainPage(raw string) bool {
	p, ok := parseURL(raw)
	return ok && len(p.segments) == 0 && p.query == ""
}

// usableID says whether an id is worth looking for inside an address.
func usableID(id string) bool {
	return len(id) >= 3 && strings.ContainsAny(id, "0123456789")
}

// idKey names a listing by the place of its id in its address, so that a slug
// that changed makes no difference. It is "" when the id is not in there.
func (p parsedURL) idKey(id string) string {
	id = strings.ToLower(id)
	if !usableID(id) {
		return ""
	}
	for i, s := range p.segments[:min(len(p.segments), maxSegments)] {
		if slices.Contains(idParts(s), id) {
			return p.at(i, id)
		}
	}
	return ""
}

func (p parsedURL) at(i int, id string) string {
	return p.host + "/" + strings.Join(p.segments[:i], "/") + "#" + id
}

// idKeys lists every key idKey could have made for this address.
func (p parsedURL) idKeys() []string {
	var out []string
	for i, s := range p.segments[:min(len(p.segments), maxSegments)] {
		for _, id := range idParts(s) {
			if usableID(id) {
				out = append(out, p.at(i, id))
			}
		}
	}
	return out
}

// idParts is where a segment can hold an id: all of it, or before or after a
// slug.
func idParts(s string) []string {
	out := []string{s}
	if i := strings.IndexAny(s, "-_."); i > 0 {
		out = append(out, s[:i])
	}
	if i := strings.LastIndexAny(s, "-_"); i > 0 {
		out = append(out, s[i+1:])
	}
	return out
}
