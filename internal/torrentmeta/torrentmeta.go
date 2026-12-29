// Package torrentmeta turns the text that comes with a torrent, or a file name,
// into scene fields. It does no I/O.
//
// A field it is not sure about stays empty.
package torrentmeta

import (
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/names"
	"github.com/Anastylosis/FSS/internal/torrent"
)

// Fields is what the text says about one video. DurationSec is only evidence
// for matching. Possible and Ambiguous are names to report, never to write.
type Fields struct {
	Title, Studio, Description, CoverURL  string
	Date                                  time.Time
	DurationSec                           int
	DurationExact                         bool // DurationSec includes the seconds
	StudioFromSite                        bool // Studio is only the name in a site tag, such as "quillfeather"
	Performers, Tags, Possible, Ambiguous []string
}

// Clean reduces the metadata of a torrent to the text that FromTorrent works
// from, without links, keys and hashes, so that it can be stored. FromTorrent
// gives the same for both.
func Clean(m torrent.Meta) torrent.Meta {
	if m.Clean {
		return m
	}
	text := stripMarkup(m.Description)
	out := torrent.Meta{
		Clean: true, Title: CleanName(m.Title), CoverURL: coverURL(m.CoverURL),
		Description: cleanText(text),
	}
	out.DurationSec, out.DurationExact = findDuration(text)
	for _, s := range m.Tags {
		if unsafe(s) || len(s) > 400 {
			continue
		}
		if s = cleanTag(s); s != "" && !unsafe(s) {
			out.Tags = append(out.Tags, s)
		}
	}
	return out
}

// CleanName does for one line, like the name of a torrent, what Clean does.
func CleanName(name string) string {
	s := cleanLine(name)
	if unsafe(s) { // rare: it shows only without the rest
		if s = strings.TrimSpace(dropUnsafe(s)); unsafe(s) {
			return ""
		}
	}
	return s
}

// FromTorrent reads the metadata of a torrent that holds a single video.
// created may be zero, known may be nil.
func FromTorrent(m torrent.Meta, created time.Time, known *names.Matcher) Fields {
	m = Clean(m)
	tags := newTagSet(m.Tags)
	p := parser{tags: tags, known: known, created: created}
	r := p.parse(m.Title)

	f := Fields{
		Title:         r.title,
		Studio:        r.studio,
		Date:          r.date,
		Description:   describe(m.Description, repeats(r)),
		CoverURL:      m.CoverURL,
		DurationSec:   m.DurationSec,
		DurationExact: m.DurationExact,
		Performers:    r.performers,
		Possible:      r.possible,
		Ambiguous:     r.ambiguous,
	}
	if countWords(f.Title) < 2 {
		f.Title = r.original
	}
	if f.Studio == "" {
		f.Studio = tags.onlySite()
		f.StudioFromSite = true
	}
	f.Tags = tags.output(f, r.group)
	guard(&f)
	f.StudioFromSite = f.StudioFromSite && f.Studio != ""
	return f
}

// repeats returns a test for lines of the description that only repeat the
// title, the studio, the date or the performers.
func repeats(r parsed) func(string) bool {
	known := map[string]bool{key(r.title): true, key(r.original): true, key(r.studio): true}
	for _, name := range append(r.performers, r.possible...) {
		known[key(name)] = true
	}
	return func(line string) bool {
		if len(line) > 4*maxLine {
			return false
		}
		k := key(line)
		if known[k] {
			return true
		}
		if words := countWords(r.title); words >= 3 && strings.Contains(k, key(r.title)) &&
			countWords(line) <= countWords(r.original)+4 && !endsSentence(line) {
			return true
		}
		rest, _ := takeDate(line, time.Time{}, false)
		if strings.ContainsRune(rest, mark) && !strings.ContainsFunc(strings.ReplaceAll(rest, string(mark), ""), isLetter) {
			return true
		}
		for _, part := range partRE.Regexp().Split(line, -1) {
			if !known[key(part)] {
				return false
			}
		}
		return true
	}
}

// FromFileName reads a file name. hints are the title and tags of the pack the
// file is in: they help to recognise a name, but nothing in the result comes
// from them alone. The second result is false unless the name gives a title of
// two words and a studio, performer or date.
func FromFileName(name string, hints []string, known *names.Matcher) (Fields, bool) {
	p := parser{tags: newTagSet(hints), known: known, file: true}
	p.tags.addTitleHints(hints)
	r := p.parse(cleanLine(name))
	f := Fields{
		Title:      r.title,
		Studio:     r.studio,
		Date:       r.date,
		Performers: r.performers,
		Possible:   r.possible,
		Ambiguous:  r.ambiguous,
	}
	guard(&f)
	ok := countWords(f.Title) >= 2 && (f.Studio != "" || len(f.Performers) > 0 || !f.Date.IsZero())
	for _, name := range append(f.Possible, f.Performers...) {
		ok = ok && key(name) != key(f.Title) // a name is no title
	}
	return f, ok
}
