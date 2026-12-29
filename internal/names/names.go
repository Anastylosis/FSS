// Package names finds known performer names in titles, file names and tags.
//
// It prefers missing a name to reporting a wrong one: a name goes to
// Hits.Certain only when nothing else could be meant.
package names

import (
	"strings"
	"unicode"

	"github.com/Anastylosis/FSS/match"
)

const (
	// minJoined is the weight a run-together name needs to be certain. Shorter
	// ones are too often ordinary words: "Rose Mary" is also "rosemary".
	minJoined = 10
	// minWeight is the weight below which a name is ignored inside a text.
	minWeight = 3
)

// Person is a known performer. Aliases resolve to Name.
type Person struct {
	Name    string
	Aliases []string
}

// Hits is what Find found. Certain and Possible hold main names, Ambiguous
// holds the shared names as they are spelled in the list of people.
type Hits struct {
	Certain, Possible, Ambiguous []string
}

// Matcher finds known names. It never changes after New, so it is safe for
// concurrent use. A nil Matcher knows nobody.
type Matcher struct {
	mains []string
	root  node
}

// level is the best result a name can give. Higher is stronger.
type level int

const (
	levelHint  level = iota // never more than possible
	levelWhole              // certain as a whole position, and as a whole tag unless it is one word
	levelText               // certain anywhere
)

type node struct {
	next map[string]*node
	name *entry
}

// entry is one spelling of a name.
type entry struct {
	owner   int
	shared  bool // more than one person has it
	blocked bool // someone else's longer name starts or ends with it
	tiny    bool
	oneWord bool // often an ordinary word too, so a tag proves nothing
	exact   bool // written out like this, not run together from several words
	level   level
	label   string
}

// New builds a Matcher. People whose main names are equal count as one person,
// and the first spelling is kept. A name equal to another person's name or
// alias is shared, and so ambiguous. Names without a letter are ignored.
func New(people []Person) *Matcher {
	m := &Matcher{}
	mainOf := map[string]int{}
	var longer []spelling

	owners := make([]int, len(people))
	for i, p := range people {
		owners[i] = -1
		main := clean(p.Name)
		if main == "" {
			continue
		}
		forms := wordForms(main)
		id := -1
		for _, words := range forms {
			if known, ok := mainOf[strings.Join(words, " ")]; ok {
				id = known
				break
			}
		}
		if id < 0 {
			id = len(m.mains)
			m.mains = append(m.mains, main)
		}
		for _, words := range forms {
			key := strings.Join(words, " ")
			if _, ok := mainOf[key]; !ok {
				mainOf[key] = id
			}
		}
		owners[i] = id
		longer = append(longer, m.addName(main, id)...)
	}
	// Main names first, so a shared name is labelled the way its owner spells it.
	for i, p := range people {
		if owners[i] < 0 {
			continue
		}
		for _, alias := range p.Aliases {
			longer = append(longer, m.addName(clean(alias), owners[i])...)
		}
	}
	for _, s := range longer {
		m.block(s)
	}
	return m
}

// spelling is one way to write a name of a person in words.
type spelling struct {
	words []string
	owner int
}

func (m *Matcher) addName(name string, owner int) []spelling {
	forms := wordForms(name)
	if len(forms) == 0 {
		return nil
	}
	// The last form keeps "O'Hara" and "Anne-Marie" as one word.
	words := forms[len(forms)-1]
	full := 0
	for _, w := range words {
		if hasLetter(w) && weight(w) > 1 {
			full++
		}
	}
	// "Jane D" could be the start of any "Jane D...", so initials do not count.
	lvl := levelWhole
	if full > 1 {
		lvl = levelText
	}
	var out []spelling
	for _, f := range forms {
		m.add(f, owner, lvl, name, entry{oneWord: len(words) == 1, exact: true})
		if len(f) > 1 {
			out = append(out, spelling{f, owner})
		}
	}
	if len(words) > 1 {
		joined := strings.Join(words, "")
		if weight(joined) < minJoined {
			lvl = levelHint
		}
		m.add([]string{joined}, owner, lvl, name, entry{})
	}
	return out
}

// add records one spelling. kind gives its oneWord and exact.
func (m *Matcher) add(words []string, owner int, lvl level, label string, kind entry) {
	n := &m.root
	for _, w := range words {
		child := n.next[w]
		if child == nil {
			child = &node{}
			if n.next == nil {
				n.next = map[string]*node{}
			}
			n.next[w] = child
		}
		n = child
	}
	joined := strings.Join(words, "")
	tiny := weight(joined) < minWeight || len([]rune(joined)) < 2
	if tiny {
		lvl = levelHint
	}
	e := &entry{owner: owner, tiny: tiny, level: lvl, label: label, oneWord: kind.oneWord, exact: kind.exact}
	switch old := n.name; {
	case old == nil || e.exact && !old.exact && old.owner != owner:
		n.name = e // "JaneDoe" is the one of that name, not "Jane Doe"
	case old.exact && !e.exact && old.owner != owner:
	default:
		old.shared = old.shared || old.owner != owner
		old.level = max(old.level, lvl)
		old.oneWord = old.oneWord && e.oneWord
		old.exact = old.exact || e.exact
	}
}

// block marks the other people's names that s starts or ends with.
func (m *Matcher) block(s spelling) {
	mark := func(e *entry) {
		if e != nil && e.owner != s.owner {
			e.blocked = true
		}
	}
	last := len(s.words) - 1
	n := &m.root
	for _, w := range s.words[:last] {
		n = n.next[w]
		mark(n.name)
	}
	for i := 1; i <= last; i++ {
		if n := m.root.walk(s.words[i:]); n != nil {
			mark(n.name)
		}
	}
}

func (n *node) walk(words []string) *node {
	for _, w := range words {
		if n = n.next[w]; n == nil {
			return nil
		}
	}
	return n
}

func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// letterMarks are apostrophes that Unicode counts as letters.
var letterMarks = strings.NewReplacer("\u02bc", "'", "\u02bb", "'")

func isApostrophe(r rune) bool { return strings.ContainsRune("'\u2018\u2019`\u00b4", r) }
func isHyphen(r rune) bool     { return strings.ContainsRune("-\u2010\u2011", r) }

// wordForms returns the words of a name, first split at all punctuation and
// then, if different, with apostrophes and hyphens left out ("ohara").
func wordForms(name string) [][]string {
	if !hasLetter(name) {
		return nil
	}
	// Lower case first: match.Normalize would split "McAdams".
	name = strings.ToLower(letterMarks.Replace(name))
	split := strings.Fields(match.Normalize(name))
	if len(split) == 0 {
		return nil
	}
	forms := [][]string{split}
	closed := strings.Map(func(r rune) rune {
		if isApostrophe(r) || isHyphen(r) {
			return -1
		}
		return r
	}, name)
	if closed != name {
		if words := strings.Fields(match.Normalize(closed)); len(words) != len(split) {
			forms = append(forms, words)
		}
	}
	return forms
}

func hasLetter(s string) bool { return strings.ContainsFunc(s, unicode.IsLetter) }

// weight measures how much a word says: one per letter or digit, three for a
// character of a script that writes a syllable or word with it.
func weight(s string) int {
	n := 0
	for _, r := range s {
		switch {
		case unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul):
			n += 3
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			n++
		}
	}
	return n
}
