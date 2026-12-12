// Package nfo generates Kodi-style .nfo XML documents from merged scene
// metadata, for media managers that read sidecar files.
package nfo

import (
	"encoding/xml"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/Anastylosis/FSS/internal/mediafetch"
	"github.com/Anastylosis/FSS/match"
)

// Movie is a Kodi-style NFO structure for a single video.
type Movie struct {
	XMLName    xml.Name `xml:"movie"`
	Title      string   `xml:"title"`
	URLs       []string `xml:"url,omitempty"`
	Premiered  string   `xml:"premiered,omitempty"`
	Plot       string   `xml:"plot,omitempty"`
	Studio     string   `xml:"studio,omitempty"`
	Thumbnails []Thumb  `xml:"thumb,omitempty"`
	Actors     []Actor  `xml:"actor,omitempty"`
	Tags       []string `xml:"tag,omitempty"`
}

// Thumb is a poster or fanart thumbnail URL with an aspect hint.
type Thumb struct {
	Aspect string `xml:"aspect,attr"`
	URL    string `xml:",chardata"`
}

// Actor is a performer credit in the NFO.
type Actor struct {
	Name string `xml:"name"`
}

// tagsAndCategories matches what `fss stash import` sends: tags, then any
// category not already present as a tag.
func tagsAndCategories(m match.MergedScene) []string {
	if len(m.Categories) == 0 {
		return m.Tags
	}
	out := append([]string(nil), m.Tags...)
	seen := map[string]bool{}
	for _, t := range m.Tags {
		seen[match.NormalizeName(t)] = true
	}
	for _, c := range m.Categories {
		if k := match.NormalizeName(c); !seen[k] {
			seen[k] = true
			out = append(out, c)
		}
	}
	return out
}

// FromMergedScene converts a cross-site merged scene into a Kodi NFO Movie.
func FromMergedScene(m match.MergedScene) Movie {
	mov := Movie{
		Title:  m.Title,
		URLs:   m.URLs,
		Plot:   m.Description,
		Studio: m.Studio,
		Tags:   tagsAndCategories(m),
	}

	if !m.Date.IsZero() && m.Date.Year() > 1 {
		mov.Premiered = m.Date.Format(time.DateOnly)
	}

	// A thumbnail whose signed expiry has passed is a dead link: writing it
	// makes the media manager fetch and fail. Omitting it is strictly better,
	// and `fss identify --poster` replaces it with a downloaded local file.
	if safeThumbURL(m.Thumbnail) && !mediafetch.Expired(m.Thumbnail, time.Now()) {
		mov.Thumbnails = []Thumb{{Aspect: "poster", URL: m.Thumbnail}}
	}

	for _, p := range m.Performers {
		mov.Actors = append(mov.Actors, Actor{Name: p})
	}

	return mov
}

// safeThumbURL reports whether s is an absolute http(s) URL with no userinfo
// and no control characters, the only form worth handing to a media manager.
func safeThumbURL(s string) bool {
	if s == "" || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return false
	}
	u, err := url.Parse(s)
	if err != nil || u.User != nil || u.Host == "" {
		return false
	}
	return u.Scheme == "http" || u.Scheme == "https"
}

// Marshal serialises a Movie to XML with an XML declaration header.
func Marshal(m Movie) ([]byte, error) {
	body, err := xml.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, err
	}
	return append([]byte(xml.Header), body...), nil
}
