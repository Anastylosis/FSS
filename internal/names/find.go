package names

import (
	"cmp"
	"slices"
	"strings"
	"unicode"

	"github.com/Anastylosis/FSS/match"
)

// token is a word, or a part of a camelCase word.
type token struct {
	text       string
	start, end int  // in parts, the smallest pieces of the text
	first      bool // starts a word
	last       bool // ends a word
	apart      bool // punctuation before it that no name contains
}

// tokenize returns the words of s, and the same text with camelCase words cut
// into parts. parts is nil when there is no such word.
func tokenize(s string) (words, parts []token) {
	s = letterMarks.Replace(strings.ToValidUTF8(s, " "))
	camel := false
	pos := 0
	var gap []rune
	for s != "" {
		end := strings.IndexFunc(s, func(r rune) bool { return !isWordRune(r) })
		if end < 0 {
			end = len(s)
		}
		raw := s[:end]
		s = s[end:]
		if plain := match.Normalize(strings.ToLower(raw)); plain != "" {
			pieces := strings.Fields(match.Normalize(raw))
			if strings.Join(pieces, "") != plain {
				pieces = []string{plain}
			}
			camel = camel || len(pieces) > 1
			apart := separates(gap)
			gap = gap[:0]
			words = append(words, token{plain, pos, pos + len(pieces), true, true, apart})
			for i, p := range pieces {
				parts = append(parts, token{p, pos, pos + 1, i == 0, i == len(pieces)-1, apart && i == 0})
				pos++
			}
		}
		next := strings.IndexFunc(s, isWordRune)
		if next < 0 {
			break
		}
		gap = append(gap, []rune(s[:next])...)
		s = s[next:]
	}
	if !camel {
		parts = nil
	}
	return words, parts
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.IsMark(r)
}

// separates reports whether gap ends a name: "Anna, Lee" and "Anna - Lee" are
// two names, "Anna.Lee" and "Anna-Lee" can be one.
func separates(gap []rune) bool {
	dots, hyphens := 0, 0
	for _, r := range gap {
		switch {
		case r == '.':
			dots++
		case isHyphen(r):
			hyphens++
		case r == '_' || unicode.IsSpace(r) || isApostrophe(r):
		default:
			return true
		}
	}
	return dots > 1 || hyphens > 0 && len(gap) > 1
}

// found is a known name at a place in the text.
type found struct {
	start, end int
	weight     int
	words      int
	inside     bool // starts or ends within a camelCase word
	clash      bool
	name       *entry
}

// scan returns every known name in tokens, and the number of lookups it took.
func (m *Matcher) scan(tokens []token) (hits []found, lookups int) {
	for i, first := range tokens {
		n, size := &m.root, 0
		for j := i; j < len(tokens); j++ {
			t := tokens[j]
			if j > i && t.apart {
				break
			}
			lookups++
			if n = n.next[t.text]; n == nil {
				break
			}
			size += weight(t.text)
			if n.name != nil && !n.name.tiny {
				hits = append(hits, found{
					start: first.start, end: t.end, weight: size, words: j - i + 1,
					inside: !first.first || !t.last, name: n.name,
				})
			}
		}
	}
	return hits, lookups
}

// pick keeps the longest names; each uses up its words. Two people's names of
// equal length that share a word clash. The result is in text order.
func pick(hits []found, size int) []found {
	slices.SortStableFunc(hits, func(a, b found) int {
		if a.inside != b.inside {
			if a.inside {
				return 1
			}
			return -1
		}
		return cmp.Or(
			cmp.Compare(b.weight, a.weight),
			cmp.Compare(a.start, b.start),
			cmp.Compare(a.end, b.end),
			cmp.Compare(b.words, a.words),
		)
	})
	used := make([]bool, size)
	var out []found
	for len(hits) > 0 {
		n := 1
		for n < len(hits) && hits[n].weight == hits[0].weight && hits[n].inside == hits[0].inside {
			n++
		}
		var group []found
		for _, h := range hits[:n] {
			if slices.Contains(used[h.start:h.end], true) {
				continue
			}
			if k := len(group); k > 0 && group[k-1].start == h.start && group[k-1].end == h.end {
				continue // the same words, read less precisely
			}
			group = append(group, h)
		}
		hits = hits[n:]
		for i := range group {
			for j := i + 1; j < len(group) && group[j].start < group[i].end; j++ {
				if a, b := group[i].name, group[j].name; a.owner != b.owner || a.shared || b.shared {
					group[i].clash, group[j].clash = true, true
				}
			}
		}
		for _, h := range group {
			if !h.clash && slices.Contains(used[h.start:h.end], true) {
				continue
			}
			for i := h.start; i < h.end; i++ {
				used[i] = true
			}
			out = append(out, h)
		}
	}
	slices.SortStableFunc(out, func(a, b found) int { return cmp.Compare(a.start, b.start) })
	return out
}

// whole returns the name that s consists of, or nil.
func (m *Matcher) whole(s string) *entry {
	words, parts := tokenize(s)
	for _, tokens := range [][]token{parts, words} {
		if len(tokens) == 0 {
			continue
		}
		n := &m.root
		for _, t := range tokens {
			if n = n.next[t.text]; n == nil {
				break
			}
		}
		if n != nil && n.name != nil {
			return n.name
		}
	}
	return nil
}

// Find looks for known names in text, a title or file name. wholeTags are the
// complete tags of a torrent with one video; leave them out for a pack.
// positions are the segments of text that fill a whole performer position.
//
// A one-word name is certain only as a whole tag or position. Results follow
// the order of text, then positions, then wholeTags.
func (m *Matcher) Find(text string, wholeTags, positions []string) Hits {
	if m == nil || len(m.mains) == 0 {
		return Hits{}
	}
	var whole []*entry
	sure := map[int]bool{}
	for _, list := range [][]string{positions, wholeTags} {
		for _, s := range list {
			e := m.whole(s)
			if e == nil {
				continue
			}
			whole = append(whole, e)
			if !e.shared && (e.level == levelText || e.level == levelWhole && !e.blocked) {
				sure[e.owner] = true
			}
		}
	}

	words, parts := tokenize(text)
	hits, _ := m.scan(words)
	size := len(words)
	if parts != nil {
		more, _ := m.scan(parts)
		hits = append(hits, more...)
		size = len(parts)
	}
	picked := pick(hits, size)
	for _, h := range picked {
		if !h.name.shared && h.name.level == levelText && !h.inside && !h.clash {
			sure[h.name.owner] = true
		}
	}

	var out Hits
	seen := map[int]bool{}
	seenShared := map[string]bool{}
	report := func(e *entry) {
		switch {
		case e.shared:
			if key := strings.ToLower(e.label); !seenShared[key] {
				seenShared[key] = true
				out.Ambiguous = append(out.Ambiguous, e.label)
			}
		case seen[e.owner]:
		case sure[e.owner]:
			seen[e.owner] = true
			out.Certain = append(out.Certain, m.mains[e.owner])
		default:
			seen[e.owner] = true
			out.Possible = append(out.Possible, m.mains[e.owner])
		}
	}
	for _, h := range picked {
		report(h.name)
	}
	for _, e := range whole {
		report(e)
	}
	return out
}
