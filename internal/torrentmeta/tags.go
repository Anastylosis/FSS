package torrentmeta

import (
	"slices"
	"strings"
	"unicode"
)

type tagKind int

const (
	tagOther tagKind = iota // a performer, or a word this package does not know
	tagCategory
	tagSite
	tagTech
)

type tag struct {
	text, key string
	kind      tagKind
}

type tagSet struct {
	list []tag
	// people holds the tags that can be a person's name, by key and run together.
	people map[string]string
	joined map[string]string
	sites  map[string]string // run together, to the name without its domain
	byKey  map[string]tagKind
	// upscaled is set if a tag says that the video is not the studio's own.
	upscaled bool
}

func newTagSet(raw []string) *tagSet {
	t := &tagSet{
		people: map[string]string{}, joined: map[string]string{},
		sites: map[string]string{}, byKey: map[string]tagKind{},
	}
	for _, s := range raw {
		if unsafe(s) || len(s) > 400 {
			continue
		}
		s = cleanTag(s)
		k := key(s)
		if k == "" {
			continue
		}
		if _, ok := t.byKey[k]; ok {
			continue
		}
		text := collapse(strings.NewReplacer(".", " ", "_", " ").Replace(s))
		kind := kindOf(s, k)
		t.byKey[k] = kind
		t.upscaled = t.upscaled || upscaleRE.MatchString(k)
		t.list = append(t.list, tag{text, k, kind})
		switch kind {
		case tagSite:
			name := siteName(s)
			t.sites[squash(name)] = name
		case tagOther:
			if nameLike(k) {
				t.people[k] = text
				if j := strings.ReplaceAll(k, " ", ""); j != k && len(j) >= 8 {
					t.joined[j] = text
				}
			}
		}
	}
	return t
}

func cleanTag(s string) string {
	return strings.TrimSpace(cutAtSpace(plainText(s), 100))
}

// addTitleHints learns the sites in the brackets of a pack's title.
func (t *tagSet) addTitleHints(hints []string) {
	for _, h := range hints {
		h = cleanLine(h)
		if !strings.HasPrefix(h, "[") {
			continue
		}
		inner, _, ok := strings.Cut(h[1:], "]")
		if name := studioIn(inner); ok && name != "" && !generic(key(name)) && !isNote(name) {
			t.sites[squash(name)] = name
		}
	}
}

func siteName(s string) string {
	if m := siteRE.FindStringSubmatch(strings.TrimSpace(s)); m != nil {
		return strings.TrimSpace(strings.ReplaceAll(m[1], ".", " "))
	}
	return strings.TrimSpace(s)
}

func kindOf(s, k string) tagKind {
	switch {
	case dateTagRE.MatchString(s), encodeTags[k], strongTechRE.MatchString(s), resolutionTagRE.MatchString(k):
		return tagTech
	case siteRE.MatchString(s):
		return tagSite
	case isStore(k):
		return tagSite
	case isTech(strings.ReplaceAll(s, ".", " "), false):
		return tagTech
	}
	for w := range strings.FieldsSeq(k) {
		if encodeTagWords[w] {
			return tagTech
		}
	}
	if generic(k) {
		return tagCategory
	}
	return tagOther
}

func isStore(k string) bool { return stores[strings.ReplaceAll(k, " ", "")] }

// generic reports whether a key is a category by its words.
func generic(k string) bool {
	if categoryTags[k] {
		return true
	}
	all := true
	for w := range strings.FieldsSeq(k) {
		if categoryWords[w] {
			return true
		}
		all = all && categoryTags[w]
	}
	return all
}

// nameLike reports whether a key has the shape of a person's name.
func nameLike(k string) bool {
	words := strings.Fields(k)
	if len(words) == 0 || len(words) > 4 || len([]rune(k)) < 3 {
		return false
	}
	if !unicode.IsLetter([]rune(k)[0]) {
		return false
	}
	for _, w := range words {
		if functionWords[w] {
			return false
		}
	}
	return true
}

func isLetter(r rune) bool { return unicode.IsLetter(r) }

// person returns the spelling of the tag that s equals.
func (t *tagSet) person(s string) (string, bool) {
	k := key(s)
	if text, ok := t.joined[k]; ok {
		return nameCase(trimName(text)), true
	}
	if _, ok := t.people[k]; ok {
		if _, site := t.sites[strings.ReplaceAll(k, " ", "")]; !site {
			return nameCase(trimName(collapse(s))), true
		}
	}
	return "", false
}

// maybePerson returns s if it equals a two-word tag that is a category by its
// second word only: "Name Bondage".
func (t *tagSet) maybePerson(s string) string {
	k := key(s)
	words := strings.Fields(k)
	if kind, ok := t.byKey[k]; !ok || kind != tagCategory || len(words) != 2 || inVocabulary(words[0]) {
		return ""
	}
	return nameCase(trimName(collapse(s)))
}

func inVocabulary(w string) bool {
	return categoryWords[w] || categoryTags[w] || functionWords[w] || strings.ContainsAny(w, "0123456789")
}

// partOfLonger reports whether a one-word key starts or ends a longer tag that
// can be a name.
func (t *tagSet) partOfLonger(k string) bool {
	for other := range t.people {
		if strings.HasPrefix(other, k+" ") || strings.HasSuffix(other, " "+k) {
			return true
		}
	}
	return false
}

// run splits words that are nothing but tags of two or more words, one after
// the other: "Name One Name Two".
func (t *tagSet) run(s string) []string {
	words := strings.Fields(s)
	const most = 4
	// from[i] is where the name that ends before word i starts, or -1.
	from := make([]int, len(words)+1)
	for i := 1; i <= len(words); i++ {
		from[i] = -1
		for n := min(most, i); n >= 2; n-- {
			if from[i-n] < 0 {
				continue
			}
			if _, ok := t.people[key(strings.Join(words[i-n:i], " "))]; ok {
				from[i] = i - n
				break
			}
		}
	}
	if len(words) == 0 || from[len(words)] < 0 {
		return nil
	}
	var out []string
	for i := len(words); i > 0; i = from[i] {
		out = append([]string{strings.Join(words[from[i]:i], " ")}, out...)
	}
	return out
}

// site returns the name if s is one of the tagged sites or a store.
func (t *tagSet) site(s string) bool {
	k := squash(siteName(s))
	_, ok := t.sites[k]
	return ok && k != ""
}

// otherSite reports whether a site is tagged that is no store and has nothing
// in common with name.
func (t *tagSet) otherSite(name string) bool {
	k := squash(name)
	found := false
	for site := range t.sites {
		if strings.Contains(site, k) || strings.Contains(k, site) {
			return false
		}
		found = found || !stores[site]
	}
	return found
}

// doubtful reports whether a key is a place or made of ordinary words only:
// "new york", "summer camp". It may still be a name.
func doubtful(k string) bool {
	if places[k] {
		return true
	}
	if first, _, more := strings.Cut(k, " "); more && givenPlaces[first] {
		return false
	}
	for w := range strings.FieldsSeq(k) {
		if !places[w] && !thingWords[w] && !categoryTags[w] {
			return false
		}
	}
	return k != ""
}

// onlySite returns the tagged site if there is exactly one that is no store.
func (t *tagSet) onlySite() string {
	found := ""
	for k, name := range t.sites {
		if stores[k] {
			continue
		}
		if found != "" {
			return ""
		}
		found = name
	}
	return found
}

// output returns the tags worth keeping beside the other fields.
func (t *tagSet) output(f Fields, group string) []string {
	drop := map[string]bool{squash(f.Studio): true, squash(group): true}
	for _, list := range [][]string{f.Performers, f.Possible, f.Ambiguous} {
		for _, name := range list {
			drop[squash(name)] = true
			for w := range strings.FieldsSeq(key(name)) {
				if t.byKey[w] == tagOther {
					drop[w] = true
				}
			}
		}
	}
	var out []string
	for _, g := range t.list {
		if g.kind == tagSite || g.kind == tagTech {
			continue
		}
		j := strings.ReplaceAll(g.key, " ", "")
		if _, site := t.sites[j]; site || drop[j] {
			continue
		}
		if g.kind == tagOther && unknownName(g.key) {
			continue
		}
		out = append(out, g.text)
	}
	return out
}

// unknownName reports whether a tag has two or three words and none that this
// package knows. Nearly all of those are performers the title does not name.
func unknownName(k string) bool {
	words := strings.Fields(k)
	return (len(words) == 2 || len(words) == 3) && !slices.ContainsFunc(words, inVocabulary)
}
