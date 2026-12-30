package works

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// Video is a library video as a server describes it.
type Video struct {
	Title string
	URLs  []string
	Files []File
	// Names are its performers and its studio.
	Names []string
	// Clip marks a part cut from another video, whose file is that video's.
	Clip bool
}

// File is one file of a video.
type File struct {
	Name     string  // with or without its directory
	Duration float64 // seconds, 0 when unknown
}

// Status says what Link found.
type Status int

const (
	None Status = iota
	Linked
	Uncertain
)

// What a link rests on.
const (
	ByURL   = "url"
	ByTitle = "title"
	ByFile  = "file"
)

// Why a link is uncertain.
const (
	DurationDiffers = "duration_differs"
	DurationUnknown = "duration_unknown"
	SeveralWorks    = "several_works"
	OtherPeople     = "other_people"
	StepPrefix      = "step_prefix"
	OtherTitle      = "other_title"
	SimilarTitle    = "similar_title"
	ShortName       = "short_name"
)

// Link is what a video has to do with the works. Works holds the one work of a
// linked video, or the candidates of an uncertain one.
type Link struct {
	Status Status
	By     string
	Reason string
	Works  []int
}

func uncertain(by, reason string, works []int) Link {
	return Link{Status: Uncertain, By: by, Reason: reason, Works: works}
}

// Link finds the work a video is a copy of: by the address of a listing, then
// by its title, then by its file name. All but the first need a duration that
// agrees, and anything short of that is uncertain.
func (c *Catalogue) Link(v Video) Link {
	names := PeopleKeys(v.Names)
	lengths := v.durations()

	byURL, shared := c.byURLs(v.URLs)
	if len(byURL) > 0 {
		return c.linkURL(byURL, lengths)
	}
	l := c.linkTitle(v, names, lengths)
	if len(shared) > 0 {
		// The address belongs to several works; a title can tell which.
		if l.Status == Linked && slices.Contains(shared, l.Works[0]) {
			return l
		}
		return uncertain(ByURL, SeveralWorks, shared)
	}
	if l.Status != None || v.Clip {
		return l
	}
	return c.linkFile(v, names)
}

func (v Video) durations() []float64 {
	var out []float64
	for _, f := range v.Files {
		if f.Duration > 0 && !v.Clip {
			out = append(out, f.Duration)
		}
	}
	return out
}

// byURLs returns the works an address alone names, and those that share one.
// An address of more works than commonTitle is a store page, not a listing.
func (c *Catalogue) byURLs(urls []string) (one, shared []int) {
	for _, raw := range urls {
		p, ok := parseURL(raw)
		if !ok {
			continue
		}
		hits := c.byURL[p.key()]
		if len(hits) == 0 {
			for _, k := range p.idKeys() {
				hits = mergeInts(hits, c.byID[k])
			}
		}
		switch {
		case len(hits) == 1:
			one = mergeInts(one, hits)
		case len(hits) <= commonTitle:
			shared = mergeInts(shared, hits)
		}
	}
	return one, shared
}

// mergeInts adds what is new in b to a, until a is longer than commonTitle.
func mergeInts(a, b []int) []int {
	a = slices.Clip(a)
	for _, n := range b {
		if len(a) > commonTitle {
			break
		}
		if !slices.Contains(a, n) {
			a = append(a, n)
		}
	}
	return a
}

func (c *Catalogue) linkURL(hits []int, lengths []float64) Link {
	var fit []int
	for _, w := range hits {
		if known, _, loose := c.Works[w].compare(lengths); !known || loose {
			fit = append(fit, w)
		}
	}
	switch len(fit) {
	case 0:
		return uncertain(ByURL, DurationDiffers, hits)
	case 1:
		return Link{Status: Linked, By: ByURL, Works: fit}
	}
	return uncertain(ByURL, SeveralWorks, fit)
}

// compare says whether both lengths are known, whether they agree, and whether
// they are at least near.
func (w *Work) compare(lengths []float64) (known, exact, loose bool) {
	for _, a := range lengths {
		for _, b := range w.lengths {
			known = true
			exact = exact || agree(a, b.seconds, b.wholeMinutes)
			loose = loose || near(a, b.seconds, b.wholeMinutes)
		}
	}
	return known, exact, loose
}

func (c *Catalogue) linkTitle(v Video, names []string, lengths []float64) Link {
	t := parseTitle(v.Title)
	if t.key() == "" {
		return Link{}
	}
	if l := c.judge(ByTitle, c.candidates(t.words, names), names, lengths); l.Status != None {
		return l
	}
	if l := c.linkStep(ByTitle, t.words, names, lengths); l.Status != None {
		return l
	}
	return c.linkLoose(ByTitle, t.words, names, lengths)
}

// linkLoose compares by looseKey, which proves nothing either.
func (c *Catalogue) linkLoose(by string, words, names []string, lengths []float64) Link {
	hits := mergeInts(nil, c.byLoose[looseKey(words)])
	if rest := peelNames(words, append(slices.Clone(names), c.scope...)); rest != nil && len(hits) == 0 {
		hits = mergeInts(hits, c.byLoose[looseKey(rest)])
	}
	if len(hits) > commonTitle {
		return Link{}
	}
	if l := c.judge(by, hits, names, lengths); l.Status == Linked || l.Reason == SeveralWorks {
		return uncertain(by, SimilarTitle, l.Works)
	}
	return Link{}
}

// candidates are the works with this title, with and without the names of the
// video's people in front.
func (c *Catalogue) candidates(words, names []string) []int {
	keys := []string{joinWords(words)}
	if rest := peelNames(words, append(slices.Clone(names), c.scope...)); rest != nil && (len(rest) > 1 || distinctive(rest)) {
		keys = append(keys, joinWords(rest))
	}
	var out []int
	for _, k := range keys {
		out = mergeInts(out, c.byTitle[k])
	}
	for _, k := range keys {
		if len(out) == 0 {
			out = mergeInts(out, c.byPeel[k])
		}
	}
	return out
}

func (c *Catalogue) judge(by string, hits []int, names []string, lengths []float64) Link {
	if len(hits) > commonTitle {
		return uncertain(by, SeveralWorks, hits[:commonTitle])
	}
	var exact, unknown, differ, strangers []int
	for _, w := range hits {
		known, ok, _ := c.Works[w].compare(lengths)
		switch {
		case !c.SamePeople(w, names):
			if ok || !known && len(c.Works[w].within) > 0 { // a title that says enough
				strangers = append(strangers, w)
			}
		case ok:
			exact = append(exact, w)
		case !known:
			unknown = append(unknown, w)
		default:
			differ = append(differ, w)
		}
	}
	switch {
	case len(exact) == 1 && !c.Works[exact[0]].Common:
		return Link{Status: Linked, By: by, Works: exact}
	case len(exact) > 0:
		return uncertain(by, SeveralWorks, exact)
	case len(unknown) > 0:
		return uncertain(by, DurationUnknown, unknown)
	case len(differ) > 0:
		return uncertain(by, DurationDiffers, differ)
	case len(strangers) > 0:
		return uncertain(by, OtherPeople, strangers)
	}
	return Link{}
}

// PeopleKeys are names of people and studios as SamePeople compares them.
func PeopleKeys(names []string) []string {
	var out []string
	for _, n := range names {
		if k := nameKey(n); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// SamePeople is false when both sides name people or studios and none is on
// both.
func (c *Catalogue) SamePeople(w int, names []string) bool {
	theirs := c.Works[w].names
	if len(names) == 0 || len(theirs)+len(c.scope) == 0 {
		return true
	}
	return c.namesBoth(w, names)
}

// linkStep compares without the "step" that some stores add before family
// words. In some catalogues that joins two works, so it proves nothing.
func (c *Catalogue) linkStep(by string, words, names []string, lengths []float64) Link {
	key := joinWords(withoutStep(words))
	hits := mergeInts(mergeInts(nil, c.byStep[key]), c.byTitle[key])
	if l := c.judge(by, hits, names, lengths); l.Status == Linked || l.Reason == SeveralWorks {
		return uncertain(by, StepPrefix, l.Works)
	}
	return Link{}
}

var (
	reFileDate = regexp.MustCompile(`^[\[(]?\d{4}[-._]\d{2}[-._]\d{2}[\])]?[-_.\s]+`)
	reExt      = regexp.MustCompile(`\.[A-Za-z0-9]{2,4}$`)
)

// fileTitles are the titles a file name can stand for: all of it, and without
// a date in front. A date elsewhere may be part of the title.
func fileTitles(name string) [][]string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = reExt.ReplaceAllString(name, "")
	out := [][]string{parseTitle(name).words}
	if rest := reFileDate.ReplaceAllString(name, ""); rest != name {
		out = append(out, parseTitle(rest).words)
	}
	return out
}

// linkFile is the weakest evidence. It never speaks against a title.
func (c *Catalogue) linkFile(v Video, names []string) Link {
	var linked, doubt Link
	for _, f := range v.Files {
		var hits []int
		var lengths []float64
		if f.Duration > 0 {
			lengths = []float64{f.Duration}
		}
		titles := fileTitles(f.Name)
		for _, words := range titles {
			if distinctive(words) {
				hits = mergeInts(hits, c.candidates(words, names))
			}
		}
		l := c.judge(ByFile, hits, names, lengths)
		for _, words := range titles {
			if l.Status != None {
				break
			}
			if l = c.linkShort(words, names, lengths); l.Status != None || !distinctive(words) {
				continue
			}
			if l = c.linkStep(ByFile, words, names, lengths); l.Status == None {
				l = c.linkLoose(ByFile, words, names, lengths)
			}
		}
		switch {
		case l.Status == Linked && linked.Status == Linked && linked.Works[0] != l.Works[0]:
			return uncertain(ByFile, SeveralWorks, append(linked.Works, l.Works[0]))
		case l.Status == Linked:
			linked = l
		case l.Status == Uncertain && doubt.Status == None:
			doubt = l
		}
	}
	if linked.Status == None {
		return doubt
	}
	if len(parseTitle(v.Title).words) > 0 {
		return uncertain(ByFile, OtherTitle, linked.Works)
	}
	return linked
}

// linkShort takes a file name too short to name one work. It is one only if
// nothing else has that title and somebody is on both sides.
func (c *Catalogue) linkShort(words, names []string, lengths []float64) Link {
	key := joinWords(words)
	hits := mergeInts(nil, c.byTitle[key])
	whole := len(hits) == 1 && strings.ContainsFunc(key, unicode.IsLetter) && c.namesBoth(hits[0], names)
	if len(hits) == 0 {
		if rest := peelNames(words, append(slices.Clone(names), c.scope...)); rest != nil {
			hits = mergeInts(hits, c.byTitle[joinWords(rest)])
		}
	}
	l := c.judge(ByFile, hits, names, lengths)
	switch {
	case l.Status == Linked && whole, l.Reason == SeveralWorks:
		return l
	case l.Status == Linked:
		return uncertain(ByFile, ShortName, l.Works)
	}
	return Link{}
}

// namesBoth reports a person or studio that the work and names share.
func (c *Catalogue) namesBoth(w int, names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool {
		return slices.Contains(c.scope, n) || slices.Contains(c.Works[w].names, n)
	})
}

// MayBe reports whether a video of this length can be the work: no length
// known says otherwise. It is no evidence that it is.
func (w *Work) MayBe(seconds float64) bool {
	known, _, loose := w.compare([]float64{seconds})
	return seconds <= 0 || !known || loose
}

// Window is the range of lengths MayBe accepts, or ok is false when the work
// has none.
func (w *Work) Window() (low, high float64, ok bool) {
	for i, l := range w.lengths {
		a, b := l.seconds-looseSeconds, l.seconds+looseSeconds
		if i == 0 || a < low {
			low = a
		}
		high = max(high, b)
	}
	return low, high, len(w.lengths) > 0
}

// NameKey is a title or file name as NamedIn looks into it.
func NameKey(s string) string { return joinWords(withoutStep(parseTitle(s).words)) }

// NamedIn reports whether a video of this length has the work's title as a part
// of one of its names, given as NameKeys. More words around a title are too
// little for a link, and too much to call the work missing.
func (w *Work) NamedIn(keys []string, seconds float64) bool {
	if _, exact, _ := w.compare([]float64{seconds}); seconds <= 0 || !exact {
		return false
	}
	return slices.ContainsFunc(keys, func(k string) bool {
		return slices.ContainsFunc(w.within, func(t string) bool { return strings.Contains(k, t) })
	})
}
