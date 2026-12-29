package torrentmeta

import (
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/internal/names"
)

type parser struct {
	tags    *tagSet
	known   *names.Matcher
	created time.Time
	file    bool
}

type parsed struct {
	title, original, studio, group  string
	date                            time.Time
	performers, possible, ambiguous []string
}

// segment is a part of a title between separators. A date leaves an empty
// segment with isDate set.
type segment struct {
	text   string
	dash   bool // a dash, not just a bar or underscore, stands before it
	isDate bool
	unsure bool // neither a sure performer nor a title
}

var (
	extensionRE = lazyre.New(`(?i)\.(?:mp4|mkv|avi|wmv|mov|flv|webm|m4v|mpe?g|ts)$`)
	groupRE     = lazyre.New(`\{([^{}]*)\}`)
	bracketRE   = lazyre.New(`[\[(]([^\[\]()]*)[\])]`)
	splitRE     = lazyre.New(`\s*[|\x{2013}\x{2014}\x{2022}]+\s*|\s+~+\s+|\s+-+\s*|-+\s+|^-+|-+$`)
	starredRE   = lazyre.New(`\*{2,}([^*]+)\*{2,}`)
	mixedRE     = lazyre.New(`_+`)
	featRE      = lazyre.New(`(?i)^(.*\S)\s+[(\[]?(?:feat\.?|ft\.?|featuring)\s+([^()\[\]]+)[)\]]?$`)
	partRE      = lazyre.New(`(?i)\s+w/\s*|\s*[,;&/]\s*(?:and\s+)?|\s+(?:and|x|\+)\s+`)
	looseRE     = lazyre.New(`(?i)\s(?:w/|x\s)`)
	ageRE       = lazyre.New(`(?i)\s*\(\d{2}(?: ?y\.?o\.?)?\)$`)
	codeRE      = lazyre.New(`^[A-Z]{2,6}(?:-[A-Z]?|[- ]?)\d{2,5}$`)
	storeRE     = lazyre.New(`^([\p{L}\p{N}. ]+?)\s*[:/|\x{2013}-]\s*(.+)$`)
	storeEndRE  = lazyre.New(`^(.+?)\s*\(([^()]+)\)$`)
	// releaseEndRE is where the title of a release name ends.
	releaseEndRE = lazyre.New(`(?i)[. ](?:xxx|\d{3,4}p)(?:[. ].*)?$`)
	dottedRE     = lazyre.New(`(?:\.[\p{L}\p{N}-]+)+$`)
	idRE         = lazyre.New(`^\d{5,}[_ ]+|[_ ]+\d{5,}$`)
	// noiseRE is a request mark, or a date in a form that is not read.
	noiseRE = lazyre.New(`(?i)^(?:req|request(?:ed)?|re-?up|repost|unknown date|\d{1,2}[-./]\d{1,2}[-./]\d{2}(?:\d{2})?|[a-z]{3}-\d{1,2}-\d{4}|\d{1,2}-[a-z]{3}-\d{4})$`)
	// hostRE is a site with an ending that siteRE does not know.
	hostRE   = lazyre.New(`(?i)^[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)*\.[a-z]{2,12}$`)
	titledRE = lazyre.New(`^\p{Lu}[\p{Ll}'\x{2019}]*(?: ?\p{Lu}[\p{L}'\x{2019}]*| (?:of|the|and|a|to))+$`)
	emptyRE  = lazyre.New(`[(\[]\s*[)\]]|\*{2,}`)
)

func (p parser) parse(s string) parsed {
	r := parsed{original: s}
	mixed := false
	s = extensionRE.Regexp().ReplaceAllString(s, "")
	if p.file {
		s = idRE.Regexp().ReplaceAllString(s, "")
		mixed = strings.Contains(s, " ") && strings.Contains(s, "_")
	}
	spaced := strings.Contains(s, " ")
	ordered := sceneRE.MatchString(s)
	if m := groupRE.FindAllStringSubmatch(s, -1); m != nil {
		r.group = m[len(m)-1][1]
		s = groupRE.Regexp().ReplaceAllString(s, " ")
	}

	var bracketNames []string
	s, bracketNames = p.takeBrackets(&r, s)
	s, r.date = takeDate(openDates(s), p.created, ordered)
	if ordered {
		s = releaseEndRE.Regexp().ReplaceAllString(s, " ")
	}
	if !spaced {
		s = strings.NewReplacer(".", " ", "_", " ", "+", " ").Replace(s)
	} else if mixed {
		s = mixedRE.Regexp().ReplaceAllString(s, " | ")
	}
	if loc := dottedRE.FindStringIndex(s); loc != nil && isTech(strings.ReplaceAll(s[loc[0]:], ".", " "), false) {
		s = s[:loc[0]]
	}
	s = replaceFunc(starredRE, s, func(m []string) string {
		if isTech(m[1], true) {
			return " "
		}
		return m[0]
	})
	s = p.dropBrackets(&r, s)
	segs := p.takeSites(&r, p.split(s))
	segs = p.takeStudioPrefix(&r, segs, ordered)
	p.takePerformers(&r, segs, bracketNames, ordered)
	r.studio = trimStudio(r.studio)
	return r
}

// takeBrackets reads the leading [..] groups. The studio is the first that a
// tag confirms as a site, or else the first that can be one. The names in
// "[Name One, Name Two]" are returned.
func (p parser) takeBrackets(r *parsed, s string) (rest string, people []string) {
	var studios []bracketStudio
	defer func() { r.studio, r.group = p.chooseStudio(studios, r.group) }()
	for {
		s = strings.TrimSpace(s)
		if !strings.HasPrefix(s, "[") {
			return s, people
		}
		end := strings.IndexByte(s, ']')
		if end < 0 {
			return s, people
		}
		inner := strings.TrimSpace(s[1:end])
		if codeRE.MatchString(inner) {
			return inner + " " + strings.TrimSpace(s[end+1:]), people
		}
		if loc := dateRE.FindStringIndex(inner); loc != nil {
			return s, people
		}
		if strings.Contains(inner, ",") {
			q := p.qualify(inner, true)
			if len(q.sure) == 0 {
				return s, people
			}
			people = append(people, q.sure...)
			s = s[end+1:]
			continue
		}
		s = s[end+1:]
		if q := p.qualify(inner, false); len(q.sure) > 1 && len(q.unsure) == 0 {
			people = append(people, q.sure...)
			continue
		}
		if isTech(inner, true) || isNote(inner) {
			continue
		}
		if name := studioIn(inner); name != "" && !isNote(name) && !p.isCategory(name) {
			studios = append(studios, bracketStudio{name, siteRE.MatchString(inner) || hostRE.MatchString(inner)})
		}
	}
}

type bracketStudio struct {
	name string
	host bool // written as a site
}

func (p parser) chooseStudio(studios []bracketStudio, group string) (studio, label string) {
	for _, s := range studios {
		if p.tags.site(s.name) {
			return s.name, group
		}
	}
	if len(studios) == 0 {
		return "", group
	}
	name := studios[0].name
	_, tagged := p.tags.byKey[key(name)]
	switch {
	case hostRE.MatchString(name):
		return "", group // the site it came from, for all we know
	case p.file && !tagged && (studios[0].host || !isTitled(name)):
		return "", group
	case p.tags.upscaled && p.tags.otherSite(name):
		// Whoever upscales a scene puts their own name first.
		return "", name
	}
	return name, group
}

// isTitled reports whether s is several words with capitals, also run together:
// "Some Studio", "SomeStudio". Without a hint a file's bracket needs that.
func isTitled(s string) bool {
	return titledRE.MatchString(s) && !doubtful(key(s))
}

// isNote reports whether a bracket is only about the release: "Part 2",
// "English Subs", "January 2025".
func isNote(s string) bool {
	found := false
	for w := range strings.FieldsSeq(key(s)) {
		switch {
		case noteWords[w]:
			found = true
		case isDigits(w), noteHelpers[w], strongTechRE.MatchString(w), weakTech[w]:
		default:
			return false
		}
	}
	return found
}

// isCategory reports whether a bracket holds a category: a word on its own, or
// two words that are also a tag. "Mom Wants Something" is a studio even if
// somebody tagged it.
func (p parser) isCategory(name string) bool {
	k := key(name)
	if _, site := p.tags.sites[strings.ReplaceAll(k, " ", "")]; site {
		return false
	}
	kind, tagged := p.tags.byKey[k]
	return categoryTags[k] || tagged && kind == tagCategory && strings.Count(k, " ") < 2
}

// studioIn returns the studio named inside brackets. A store gives the name
// after it, or nothing.
func studioIn(s string) string {
	s = strings.TrimSpace(s)
	if m := storeEndRE.FindStringSubmatch(s); m != nil && isStore(key(siteName(m[2]))) {
		s = m[1]
	}
	for range 3 {
		if isStore(key(siteName(s))) || isStore(key(s)) {
			return ""
		}
		// "OnlyFans @name", but "Of" is a word.
		if first, rest, ok := strings.Cut(s, " "); ok && isStore(key(siteName(first))) && first != "Of" && first != "of" {
			s = strings.TrimSpace(rest)
			continue
		}
		m := storeRE.FindStringSubmatch(s)
		if m == nil || !isStore(key(siteName(m[1]))) {
			break
		}
		s = strings.TrimSpace(m[2])
	}
	// "Site / Network": the first is as good as the other, unless it is a store.
	first, _, _ := strings.Cut(s, "/")
	first, _, _ = strings.Cut(first, " - ")
	first = trimStudio(siteName(strings.ReplaceAll(first, "_", " ")))
	if !strings.ContainsFunc(first, isLetter) || len([]rune(first)) > 60 {
		return ""
	}
	return collapse(first)
}

// trimStudio cuts punctuation. "!" and "?" at the end may belong to the name.
func trimStudio(s string) string {
	const around = " .,;:-_*@#=~|/\\\"'&+"
	s = strings.Trim(s, around)
	if strings.Count(s, "(") != strings.Count(s, ")") || strings.Count(s, "[") != strings.Count(s, "]") {
		s = strings.Trim(s, around+"()[]")
	}
	return s
}

// dropBrackets removes brackets about the encoding, stores and sites.
func (p parser) dropBrackets(r *parsed, s string) string {
	s = replaceFunc(bracketRE, s, func(m []string) string {
		inner := strings.TrimSpace(m[1])
		if isTech(inner, true) || isStore(key(siteName(inner))) || noiseRE.MatchString(inner) {
			return " "
		}
		if tagged := p.tags.site(inner); tagged || siteRE.MatchString(inner) {
			if tagged && r.studio == "" {
				r.studio = siteName(inner)
			}
			return " "
		}
		if q := p.qualify(inner, false); len(q.sure) > 0 {
			return " | " + inner + " | "
		}
		return m[0]
	})
	return emptyRE.Regexp().ReplaceAllString(s, " ")
}

func replaceFunc(re *lazyre.Regexp, s string, f func([]string) string) string {
	var b strings.Builder
	pos := 0
	for _, loc := range re.FindAllStringSubmatchIndex(s, -1) {
		m := make([]string, len(loc)/2)
		for i := range m {
			if loc[2*i] >= 0 {
				m[i] = s[loc[2*i]:loc[2*i+1]]
			}
		}
		b.WriteString(s[pos:loc[0]])
		b.WriteString(f(m))
		pos = loc[1]
	}
	b.WriteString(s[pos:])
	return b.String()
}

func (p parser) split(s string) []segment {
	var segs []segment
	dash := false
	add := func(text string) {
		if strings.ContainsRune(text, mark) {
			segs = append(segs, segment{isDate: true, dash: dash})
			dash = false
			return
		}
		if p.file {
			text = openHyphens(text)
		}
		text = trimTech(tidy(text))
		if text == "" || isTech(text, false) || noiseRE.MatchString(text) || encodeTags[key(text)] {
			return
		}
		if m := featRE.FindStringSubmatch(text); m != nil {
			segs = append(segs, segment{text: tidy(m[1]), dash: dash}, segment{text: tidy(m[2]), dash: true})
		} else if m := storeEndRE.FindStringSubmatch(text); m != nil && countWords(m[2]) > 1 && len(p.qualify(m[1], false).sure) > 0 {
			segs = append(segs, segment{text: tidy(m[1]), dash: dash}, segment{text: tidy(m[2]), dash: true})
		} else {
			segs = append(segs, segment{text: text, dash: dash})
		}
		dash = false
	}
	pos := 0
	for _, loc := range splitRE.FindAllStringIndex(s, -1) {
		add(s[pos:loc[0]])
		dash = dash || strings.ContainsAny(s[loc[0]:loc[1]], "-\u2013\u2014")
		pos = loc[1]
	}
	add(s[pos:])
	return segs
}

// openHyphens reads "some-longer-title" as separate words.
func openHyphens(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if (strings.Count(w, "-") >= 2 || len(words) == 1) && !isTech(w, false) {
			words[i] = strings.ReplaceAll(w, "-", " ")
		}
	}
	return strings.Join(words, " ")
}

func tidy(s string) string {
	s = strings.Trim(collapse(s), " -_*,;:|~+")
	for _, q := range []string{`""`, "\u201c\u201d", "''"} {
		open, end := string([]rune(q)[0]), string([]rune(q)[1])
		if len(s) > len(open)+len(end) && strings.HasPrefix(s, open) && strings.HasSuffix(s, end) &&
			!strings.Contains(s[len(open):len(s)-len(end)], open) {
			s = strings.TrimSpace(s[len(open) : len(s)-len(end)])
		}
	}
	if inner := strings.Trim(s, "[]"); codeRE.MatchString(inner) {
		return inner
	}
	if s == "(" || s == ")" || s == "[" || s == "]" {
		return ""
	}
	return s
}

// trimTech cuts "1080p x265" and the like off the end.
func trimTech(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		w = strings.Trim(w, "()[],")
		starts := i+1 < len(words) && (strings.EqualFold(w, "full") || strings.EqualFold(w, "ultra")) && strings.EqualFold(words[i+1], "hd") ||
			strongTechRE.MatchString(w) || releaseRE.MatchString(w) ||
			i > 0 && strings.EqualFold(w, "xxx") || hyphenTech(strings.ToLower(w)) ||
			i+1 < len(words) && isDigits(w) && strings.EqualFold(words[i+1], "fps")
		if starts && (isTech(strings.Join(words[i:], " "), false) || i == len(words)-1 || onlySource(words[i:])) {
			return tidy(strings.Join(words[:i], " "))
		}
	}
	return s
}

// onlySource reports whether words after a resolution only name the encoding, a
// year and the store, as in "1080p 2021 OnlyFans Exclusive".
func onlySource(words []string) bool {
	store := false
	for _, w := range words {
		k := key(strings.Trim(w, "()[],"))
		if isStore(k) {
			store = true
		} else if k != "exclusive" && !isTech(k, true) && !dateTagRE.MatchString(k) {
			return false
		}
	}
	return store
}

func isDigits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// takeSites removes segments that only name a store or a tagged site.
func (p parser) takeSites(r *parsed, segs []segment) []segment {
	var out []segment
	for i, g := range segs {
		if !g.isDate {
			// "Site.com / Network - ..."
			if first, _, ok := strings.Cut(g.text, " / "); ok && i == 0 && r.studio == "" && siteRE.MatchString(first) {
				r.studio = studioIn(g.text)
				continue
			}
			if isStore(key(siteName(g.text))) {
				continue
			}
			same := r.studio != "" && squash(g.text) == squash(r.studio)
			if _, person := p.tags.person(g.text); same && !person {
				continue
			}
			if (i == 0 || i == len(segs)-1) && r.studio == "" && len(segs) > 1 && p.tags.site(g.text) {
				r.studio = siteName(g.text)
				continue
			}
		}
		out = append(out, g)
	}
	// "Some Title SiteName"
	if n := len(out); r.studio == "" && n > 0 && !out[n-1].isDate {
		words := strings.Fields(out[n-1].text)
		if last := len(words) - 1; last > 0 && p.tags.site(words[last]) && !functionWords[key(words[last-1])] && !isStore(key(siteName(words[last]))) {
			r.studio = siteName(words[last])
			out[n-1].text = tidy(strings.Join(words[:last], " "))
		}
	}
	return out
}

// takeStudioPrefix reads "Studio - date - ...".
func (p parser) takeStudioPrefix(r *parsed, segs []segment, ordered bool) []segment {
	if r.studio != "" || len(segs) < 3 && !ordered || len(segs) < 2 || segs[0].isDate || !segs[1].isDate {
		return segs
	}
	first := segs[0].text
	words := len(strings.Fields(first))
	if words > 4 || generic(key(first)) || countWords(first) == 0 {
		return segs
	}
	if name, _ := p.resolve(first); name != "" {
		if words == 1 && p.tags.joined[key(first)] == "" {
			// A channel or a performer.
			r.possible = append(r.possible, name)
			segs[0].unsure = true
		}
		return segs
	}
	rest := 0
	for _, g := range segs[2:] {
		if !g.isDate {
			rest++
		}
	}
	if !ordered && rest < 2 && (words > 1 || len(p.qualify(segs[2].text, false).sure) == 0) {
		return segs
	}
	r.studio = siteName(first)
	return segs[1:]
}

type status int

const (
	statusNone status = iota
	statusSure
	statusPossible
	statusAmbiguous
)

// resolve returns the performer that s names as a whole.
func (p parser) resolve(s string) (string, status) {
	s = strings.TrimSpace(ageRE.Regexp().ReplaceAllString(s, ""))
	h := p.known.Find("", nil, []string{s})
	if len(h.Certain) > 0 {
		return h.Certain[0], statusSure
	}
	if len(h.Ambiguous) > 0 {
		return h.Ambiguous[0], statusAmbiguous
	}
	name, ok := p.tags.person(s)
	if len(h.Possible) > 0 {
		return h.Possible[0], statusPossible
	}
	if !ok {
		return "", statusNone
	}
	if k := key(s); !strings.Contains(k, " ") && p.tags.partOfLonger(k) {
		return name, statusPossible
	}
	if doubtful(key(s)) {
		return name, statusPossible
	}
	return name, statusSure
}

// qualified is what a segment gives when read as a list of performers.
type qualified struct {
	sure, unsure, ambiguous []string
	parts                   []string // the spellings in the segment
	single                  bool     // only one-word names
	known                   bool     // a name of several words is a known one
}

func (p parser) qualify(s string, position bool) qualified {
	var q qualified
	q.single = true
	var missed []string
	for _, part := range partRE.Regexp().Split(s, -1) {
		if part = strings.Trim(part, " ,;:-*\""); part == "" {
			continue
		}
		found := []string{part}
		if _, st := p.resolve(part); st == statusNone {
			found = p.tags.run(part)
		}
		if len(found) == 0 {
			if !looksLikeName(part) {
				return qualified{}
			}
			missed = append(missed, nameCase(trimName(part)))
			continue
		}
		for _, one := range found {
			name, st := p.resolve(one)
			q.parts = append(q.parts, one)
			switch st {
			case statusSure:
				q.sure = append(q.sure, name)
				if strings.Contains(key(one), " ") {
					q.single = false
					q.known = q.known || len(p.known.Find("", nil, []string{one}).Certain) > 0
				}
			case statusPossible:
				q.single = q.single && !doubtful(key(one))
				q.unsure = append(q.unsure, name)
			case statusAmbiguous:
				q.ambiguous = append(q.ambiguous, name)
			}
		}
	}
	if len(q.sure)+len(q.unsure)+len(q.ambiguous) == 0 || len(missed) > 0 && (q.single || looseRE.MatchString(s)) || q.single && !position {
		return qualified{}
	}
	q.unsure = append(q.unsure, missed...)
	return q
}

// looksLikeName is for a name nobody knows beside one that is known.
func looksLikeName(s string) bool {
	k := key(s)
	return nameLike(k) && !generic(k) && len(strings.Fields(k)) <= 3 && nameCase(s) == s && s != strings.ToLower(s)
}

// takePerformers finds the one segment that lists the performers, and builds
// the title from the others.
func (p parser) takePerformers(r *parsed, segs []segment, extra []string, ordered bool) {
	var texts []int
	for i, g := range segs {
		if !g.isDate {
			texts = append(texts, i)
		}
	}
	all := map[int]qualified{}
	var hits []int
	for n, i := range texts {
		q := p.qualify(segs[i].text, n == 0 && len(texts) > 1)
		if segs[i].unsure && !q.known {
			continue
		}
		if len(q.parts) > 0 {
			all[i] = q
			hits = append(hits, i)
		}
	}
	hits, titles := p.titleNames(all, hits, texts)
	if slices.ContainsFunc(hits, func(i int) bool { return all[i].known }) {
		hits = slices.DeleteFunc(hits, func(i int) bool { return !all[i].known })
	}
	for _, i := range titles {
		r.possible = append(r.possible, all[i].sure...)
	}
	var positions []string
	taken := map[int]bool{}
	take := func(i int) {
		q := all[i]
		r.performers = append(r.performers, q.sure...)
		r.possible = append(r.possible, q.unsure...)
		r.ambiguous = append(r.ambiguous, q.ambiguous...)
		positions = append(positions, q.parts...)
		taken[i] = len(q.sure) > 0
	}
	switch {
	case len(hits) == 1 && len(texts) == 1 && len(all[hits[0]].parts) == 1 && !all[hits[0]].known:
		// A tag that is the whole title may as well be the title.
		r.possible = append(r.possible, all[hits[0]].sure...)
	case len(hits) == 1, len(hits) > 0 && all[hits[0]].known, sameNames(all, hits):
		for _, i := range hits {
			take(i)
		}
	case len(hits) > 1:
		for _, i := range hits {
			r.possible = append(r.possible, all[i].sure...)
			r.possible = append(r.possible, all[i].unsure...)
		}
	case len(texts) > 1 && !slices.Contains(titles, texts[0]):
		if name := p.tags.maybePerson(segs[texts[0]].text); name != "" {
			r.possible = append(r.possible, name)
		}
		if first := segs[texts[0]].text; len(strings.Fields(first)) <= 3 {
			positions = partRE.Regexp().Split(first, -1)
		}
	}
	r.performers = append(r.performers, extra...)

	var title strings.Builder
	var scan, scanSure []string
	dash := false
	for i, g := range segs {
		dash = dash || g.dash
		afterDate := i > 0 && segs[i-1].isDate
		if g.isDate {
			continue
		}
		scan = append(scan, g.text)
		if !slices.Contains(titles, i) {
			scanSure = append(scanSure, cutPhrases(g.text))
		}
		if taken[i] {
			dash = true
			continue
		}
		text := g.text
		if len(hits)+len(titles) == 0 && (ordered || r.studio != "") && afterDate {
			text = p.leadingNames(r, text)
		}
		if title.Len() > 0 {
			if dash {
				title.WriteString(" -")
			}
			title.WriteByte(' ')
		}
		title.WriteString(text)
		dash = false
	}
	r.title = tidy(title.String())

	h := p.known.FindInTitle(strings.Join(scan, " | "), p.wholeTags(), positions)
	if len(h.Certain) > 0 {
		sure := p.known.FindInTitle(strings.Join(scanSure, " | "), p.wholeTags(), positions).Certain
		better := len(r.performers) > 0 && (len(taken) == 0 || slices.ContainsFunc(hits, func(i int) bool { return taken[i] && !all[i].single }))
		sure = unique(sure, p.phrases(sure, r.performers, scanSure, positions, better))
		h.Possible = append(h.Possible, unique(h.Certain, sure)...)
		h.Certain = sure
	}
	r.performers = unique(append(r.performers, h.Certain...), nil)
	r.possible = unique(append(r.possible, h.Possible...), r.performers)
	r.ambiguous = unique(append(r.ambiguous, h.Ambiguous...), nil)
}

// phrases returns those of the names found inside a title that may be ordinary
// words there: beside a better performer segment every one that no tag
// confirms, and without one the aliases.
func (p parser) phrases(found, performers, texts, positions []string, better bool) []string {
	var tags []string
	for _, g := range p.tags.list {
		tags = append(tags, g.text)
	}
	confirmed := append(p.known.Find("", tags, positions).Certain, performers...)
	var out []string
	for _, name := range unique(found, confirmed) {
		main := names.New([]names.Person{{Name: name}}).FindInTitle(strings.Join(texts, " | "), nil, nil)
		if better || len(main.Certain) == 0 {
			out = append(out, name)
		}
	}
	return out
}

// cutPhrases takes ordinary phrases out of a title: "Red Hair Adventure" does
// not name the performer with the alias "Red Hair".
func cutPhrases(s string) string {
	ordinary := func(w string) bool { return inVocabulary(w) || thingWords[w] }
	words := strings.Fields(s)
	for i := 0; i < len(words); i++ {
		for n := min(3, len(words)-i); n > 1; n-- {
			if k := key(strings.Join(words[i:i+n], " ")); doubtful(k) || !slices.ContainsFunc(strings.Fields(k), func(w string) bool { return !ordinary(w) }) {
				words = slices.Replace(words, i, i+n, "|")
				break
			}
		}
	}
	return strings.Join(words, " ")
}

// titleNames takes out of hits the segments that are more likely the title: a
// name that only the server knows, and that is the whole title or stands beside
// a better performer segment. An alias is often an ordinary phrase, so alone it
// counts only at the front.
func (p parser) titleNames(all map[int]qualified, hits, texts []int) (rest, titles []int) {
	tagged := p.known.Find("", p.wholeTags(), nil).Certain
	weak := func(i int) bool {
		q := all[i]
		if !q.known || len(q.parts) != 1 || slices.Contains(tagged, q.sure[0]) {
			return false
		}
		_, person := p.tags.person(q.parts[0])
		return !person
	}
	alias := func(i int) bool { return squash(all[i].parts[0]) != squash(all[i].sure[0]) }
	better := slices.ContainsFunc(hits, func(i int) bool { return len(all[i].sure) > 0 && !all[i].single && !weak(i) })
	mains := map[string]bool{}
	for _, i := range hits {
		if weak(i) && !alias(i) {
			mains[all[i].sure[0]] = true
		}
	}
	for _, i := range hits {
		var title bool
		switch {
		case !weak(i):
		case better || len(texts) == 1 || len(mains) > 1:
			title = true
		case alias(i):
			title = len(mains) > 0 || i != texts[0] || cutPhrases(all[i].parts[0]) != all[i].parts[0]
		}
		if title {
			titles = append(titles, i)
		} else {
			rest = append(rest, i)
		}
	}
	return rest, titles
}

// sameNames reports whether every segment repeats a name of the first:
// "Name One - Some Title - Name One".
func sameNames(all map[int]qualified, hits []int) bool {
	if len(hits) == 0 {
		return false
	}
	for _, i := range hits[1:] {
		if !slices.ContainsFunc(all[i].sure, func(s string) bool {
			return slices.ContainsFunc(all[hits[0]].sure, func(t string) bool { return key(s) == key(t) })
		}) {
			return false
		}
	}
	return true
}

// wholeTags are the tags that may be a performer. A pack's tags are no evidence.
func (p parser) wholeTags() []string {
	if p.file {
		return nil
	}
	var out []string
	for _, g := range p.tags.list {
		if g.kind == tagOther {
			out = append(out, g.text)
		}
	}
	return out
}

// leadingNames reads the names after the date in Studio.YY.MM.DD.Name.Title,
// and returns the text without them if enough is left.
func (p parser) leadingNames(r *parsed, s string) string {
	words := strings.Fields(s)
	i := 0
	found := false
next:
	for i < len(words) {
		start := i
		if found && (strings.EqualFold(words[i], "and") || words[i] == "&" || words[i] == "+") {
			start++
		}
		for n := min(4, len(words)-start); n >= 2; n-- {
			if name, st := p.resolve(strings.Join(words[start:start+n], " ")); st == statusSure {
				r.performers = append(r.performers, name)
				found = true
				i = start + n
				continue next
			}
		}
		break
	}
	rest := strings.Join(words[i:], " ")
	if found && i == len(words) {
		return ""
	}
	if !found || (functionWords[key(words[i])] || countWords(rest) < 2) {
		return s
	}
	return rest
}

// unique drops repeats and everything in except.
func unique(list, except []string) []string {
	seen := map[string]bool{}
	for _, s := range except {
		seen[key(s)] = true
	}
	var out []string
	for _, s := range list {
		if k := key(s); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, s)
		}
	}
	return out
}
