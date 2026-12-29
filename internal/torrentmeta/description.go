package torrentmeta

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Anastylosis/FSS/internal/lazyre"
)

const (
	// maxOutput caps the description, in runes.
	maxOutput = 5000
	// minWords is what a paragraph needs to count as prose without a heading.
	minWords = 12
)

type headingKind int

const (
	noHeading   headingKind = iota
	descHeading             // the description follows
	plotHeading             // probably the description
	infoHeading             // facts, or a short description
	endHeading              // something else follows
)

var headings = func() map[string]headingKind {
	m := map[string]headingKind{}
	add := func(kind headingKind, list string) {
		for h := range strings.SplitSeq(list, "|") {
			m[h] = kind
		}
	}
	add(descHeading, "description|quick description|short description|scene description|video description|official description|oficial description|"+
		"movie description|site description|description from the site|synopsis|storyline|story line|scene synopsis")
	add(plotHeading, "plot|summary|scene summary|story|about|about this video|about the scene|overview|info")
	add(endHeading, "screens|screenshots|screenshot|screen shots|screencaps|screen caps|screenlist|contact sheet|"+
		"previews|preview|preview gifs|gifs|images|image|thumbnails|thumbs|thumbnail|video captures|captures|cover|"+
		"covers|poster|links|link|mediainfo|media info|technical information|technical info|technical details|"+
		"technical|file info|file information|file details|video info|general information|general|information|"+
		"cast|starring|performers|performer|performer list|actors|actress|actresses|models|"+
		"model|tags|genres|genre|categories|sex acts|sex acts keywords|sex acts and keywords|includes|"+
		"scene includes|keywords|video|audio|specs|other|notes|note|menu|studio|title|download|personal description|"+
		"personal summary|release description|release notes|uploader notes|release info|encode info|encoding|"+
		"encoding details|encoding settings|comments|gallery|animation|photos|contents|content|file list")
	add(infoHeading, "details|scene details|video details")
	return m
}()

// headingOf reads a line as a heading, also "D E T A I L S" and "[plot]".
func headingOf(line string) headingKind {
	if len(line) > 120 {
		return noHeading
	}
	words := strings.Fields(strings.ReplaceAll(line, string(mark), " "))
	spelled := len(words) > 3
	for _, w := range words {
		spelled = spelled && len(w) == 1
	}
	if spelled {
		// Wider gaps separate the words.
		var parts []string
		for part := range strings.SplitSeq(strings.TrimSpace(line), "  ") {
			if part = strings.ReplaceAll(part, " ", ""); part != "" {
				parts = append(parts, part)
			}
		}
		line = strings.Join(parts, " ")
	}
	return headings[key(line)]
}

// domainEnds that are also words count only in one case, so that "the end.It was"
// stays a missing space.
const (
	domainEnds = `com|net|org|xxx|tv|info|biz|porn|sex|adult|cam|club|site|online|store|shop|app|dev|io|co|cc|ws|ly|gg|gl|` +
		`uk|de|nl|pl|cz|fr|ru|eu|jp|ch|se|es|ca|im|sx|su|la|li|lu|fm|vip|red|link|live|pics|pw|top|xyz|today|tube|mobi|fans|test|invalid|onion|рф`
	wordEnds = `me|to|it|is|be|at|us|in|am|my|so|no|ME|TO|IT|IS|BE|AT|US|IN|AM|MY|SO|NO`
)

var (
	// The first form is an ordinary domain, the second any with a path or port.
	domainRE = lazyre.New(`(?i)[\p{L}\p{N}_](?:[\p{L}\p{N}_-]*\.)+(?:(?:` + domainEnds + `|(?-i:` + wordEnds + `))(?:$|[^\p{L}\p{N}_])|\p{L}[\p{L}\p{N}-]+(?:/|:\d))`)
	// "site[.]com", "site (dot) com", "site dot com"
	hiddenRE = lazyre.New(`(?i)[\p{L}\p{N}]\s?[\[({]\s?(?:\.|dot|,)\s?[\])}]\s?\p{L}|\p{L} (?:dot|\.) (?:com|net|org)\b`)
	schemeRE = lazyre.New(`(?i)(?:[a-z][a-z0-9+.-]*:/|hxxp|magnet:|mailto:|www\d?\.|\[url|\[img|[\p{L}\p{N}.]@[\p{L}\p{N}])`)

	// "site . example" would end a sentence.
	spacedDotRE = lazyre.New(`([\p{L}\p{N}]) \. (\p{L}[\p{L}\p{N}-]+\s*/)`)

	sentenceRE = lazyre.New(`[.!?\x{2026}]+["'\x{201d}\x{2019})]*\s+`)
	smileyRE   = lazyre.New(`(^|\s):[a-z][a-z0-9_]*:`)
	bbLeftRE   = lazyre.New(`(?i)\[/?(?:(?:b|i|u|s|\*|#)\]|[a-z]+\d?=[^\]\s]*|/?(?:size|colou?r|font|align|center|quote|spoiler|table|td|tr|bg|url|img)\b[^\]\n]{0,200})\]?`)
	labelRE    = lazyre.New(`(?i)^[\s\p{P}\p{S}]*(?:complete name|(?:video |picture )?quality|file ?name|file ?size|size|format|file type|type|container|duration|length|` +
		`run ?time|play ?time|resolution|dimensions?|width|height|aspect(?: ratio)?|(?:average |avg\.? |overall |video |audio |nominal )?bit ?rate[^:.]{0,25}|codec[^:.]{0,25}|` +
		`(?:average )?frame ?rate|fps|video|audio|general|channels?|sampl(?:e|ing) rate|language|subtitles?|source|studio|site|network|series|` +
		`title|original title|scene title|movie|name|year|date|(?:release|released|publish|upload|air) ?(?:date|on)?|released|published|starring|stars?|cast|featuring|` +
		`actors?|actress(?:es)?|models?|performers?|pornstars?|girls?|male|female|director|genres?|tags?|keywords?|categor(?:y|ies)|` +
		`(?:scene )?includes|sex acts[^:.]{0,25}|positions?|quality|re-?encode[^:.]{0,25}|encod[^:.]{0,25}|writing[^:.]{0,25}|profile|pixel format|scan type|` +
		`url|link|links|homepage|stashdb[^:.]{0,25}|iafd[^:.]{0,25}|scenes?|age|country|ethnicity|hair[^:.]{0,25}|measurements|height|weight|price|views|likes|rating|` +
		`password|screens?|screenshots?|uploader|uploaded[^:.]{0,25}|credits?|note|notes|p\.?s\.?|specs?|v\.?length)\s*[.\s]*(?:[:=\x{2013}]|\s-)`)
	durationLineRE = lazyre.New(`(?i)^\W*\d+ ?(?:min(?:ute)?s?|mins?|sec(?:ond)?s?|hours?|[mg]i?b)\W*$`)
	chatterRE      = lazyre.New(`(?i)\b(?:please seed|seeding|re-?seed\w*|seeders?|leech\w*|my (?:other )?uploads?|uploader|uploads|uploaded|` +
		`re-?uploads?|torrents?|tracker|pass ?key|auth ?key|info ?hash|re-?encod\w*|media ?info|screen ?shots?|screencaps?|contact sheet|thumbnails?|click (?:on|to|here|image|the)|` +
		`full[- ]size|higher bitrate|highest quality|best quality|upscaled?|freeleech|bitrate|\d+ ?kbps|crf|hevc|x26[45]|h\.?26[45]|av1|handbrake|ffmpeg|bbcode|` +
		`(?:thanks|credits?|props|kudos) (?:to|goes|go)|thanks for (?:seeding|sharing|watching|the)|credits? for|all credit|originally (?:posted|released|shared)|request(?:ed)? by|` +
		`in \d{3,4}p|\d{3,4}p (?:quality|version|resolution)|file ?size|downloads?|downloading|web-?dl|stashdb|private message|pm me|ratio|` +
		`subscribe|link in (?:my )?bio|follow me on|manyvids|onlyfans|clips4sale|fansly)\b`)
)

// functionWord counts make prose recognisable against lists of names and tags.
func isProse(s string, least int) bool {
	words, small, letters, other := 0, 0, 0, 0
	for _, w := range strings.Fields(s) {
		k := key(w)
		if k == "" {
			continue
		}
		words++
		if functionWords[k] {
			small++
		}
	}
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsMark(r):
			letters++
		case unicode.IsSpace(r):
		default:
			other++
		}
	}
	if letters == 0 || other*3 > letters {
		return false
	}
	latin := strings.IndexFunc(s, func(r rune) bool { return unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) }) < 0
	if !latin {
		return words >= least || letters >= 6*least
	}
	return words >= least && small*12 >= words
}

func hasLink(s string) bool {
	return unsafe(s) || schemeRE.MatchString(s) || domainRE.MatchString(s) || hiddenRE.MatchString(s)
}

// cleanText keeps of text made by stripMarkup what describe can use: headings,
// lines of prose without links, and marks where something else was.
func cleanText(text string) string {
	var out []string
	gap := func() {
		if n := len(out); n == 0 || out[n-1] != string(mark) {
			out = append(out, string(mark))
		}
	}
	keyFollows := false
	for line := range strings.SplitSeq(joinSplit(text), "\n") {
		line = strings.TrimSpace(smileyRE.Regexp().ReplaceAllString(line, "$1"))
		if keyFollows && strings.ContainsFunc(line, func(r rune) bool { return !notWord(r) }) {
			gap()
			keyFollows = secretEndRE.MatchString(line)
			continue
		}
		keyFollows = keyFollows || secretEndRE.MatchString(line)
		if strings.Trim(line, string(mark)+" \t") == "" {
			if line != "" {
				gap()
			} else if n := len(out); n > 0 && out[n-1] != "" {
				out = append(out, "")
			}
			continue
		}
		if headingOf(line) != noHeading {
			if hasLink(line) {
				gap()
			} else {
				out = append(out, line)
			}
			continue
		}
		if head, rest, ok := strings.Cut(line, ":"); ok && len(head) < 40 {
			if kind := headingOf(head); (kind == descHeading || kind == plotHeading) && !hasLink(head) {
				out = append(out, head)
				line = strings.TrimSpace(rest)
			}
		}
		switch clean, ok := cleanProse(line); {
		case !ok:
			gap()
		case clean != "":
			out = append(out, clean)
		}
	}
	// What only shows as a link across lines.
	for n := 2; n <= 3; n++ {
		for i := 0; i+n <= len(out); i++ {
			if hasLink(strings.Join(out[i:i+n], "\n")) {
				for k := i; k < i+n; k++ {
					out[k] = string(mark)
				}
			}
		}
	}
	if text = strings.TrimSpace(strings.Join(out, "\n")); unsafe(text) {
		return ""
	}
	return text
}

// describe picks the description out of text made by cleanText.
// Lines for which skip is true are left out.
func describe(text string, skip func(line string) bool) string {
	type section struct {
		kind   headingKind
		blocks [][]string // of paragraphs
	}
	sections := []section{{}}
	var para []string
	fresh := true // the next paragraph starts a block
	flush := func() {
		if len(para) == 0 {
			return
		}
		p := strings.Join(para, "\n")
		para = nil
		s := &sections[len(sections)-1]
		if fresh {
			s.blocks = append(s.blocks, nil)
			fresh = false
		}
		s.blocks[len(s.blocks)-1] = append(s.blocks[len(s.blocks)-1], p)
	}
	for line := range strings.SplitSeq(text, "\n") {
		if strings.Trim(line, string(mark)) == "" {
			// A picture or a gap: only the gap keeps a block together.
			flush()
			fresh = fresh || line != ""
			continue
		}
		if kind := headingOf(line); kind != noHeading {
			flush()
			sections = append(sections, section{kind: kind})
			fresh = true
			continue
		}
		if skip(line) {
			flush()
			fresh = true
			continue
		}
		para = append(para, line)
	}
	flush()

	under := func(kind headingKind) string {
		for _, s := range sections {
			if s.kind != kind {
				continue
			}
			for _, b := range s.blocks {
				b = withoutTitle(b)
				if joined := strings.Join(b, "\n\n"); isProse(joined, 5) {
					return joined
				}
			}
		}
		return ""
	}
	for _, kind := range []headingKind{descHeading, plotHeading} {
		if found := under(kind); found != "" {
			return finish(found)
		}
	}
	best := ""
	for _, s := range sections {
		for _, b := range s.blocks {
			b = proseOnly(withoutTitle(b))
			if joined := strings.Join(b, "\n\n"); len(joined) > len(best) {
				best = joined
			}
		}
	}
	if best == "" {
		best = under(infoHeading)
	}
	return finish(best)
}

// withoutTitle drops short lines on top that are no sentence, unless nothing
// else is there.
func withoutTitle(paras []string) []string {
	text := strings.Split(strings.Join(paras, "\n\n"), "\n")
	start := 0
	for start < len(text)-1 && (text[start] == "" || !endsSentence(text[start]) && countWords(text[start]) <= 12) {
		start++
	}
	if start == 0 || !isProse(strings.Join(text[start:], " "), 5) {
		return paras
	}
	return strings.Split(strings.Join(text[start:], "\n"), "\n\n")
}

func endsSentence(s string) bool {
	s = strings.TrimRight(s, "\"' )*\u201d\u2019")
	r, _ := utf8.DecodeLastRuneInString(s)
	return strings.ContainsRune(".!?,;:-\u2026\u3002\uff01\uff1f", r)
}

// proseOnly keeps the paragraphs between the first and last that are prose.
func proseOnly(paras []string) []string {
	first, last := -1, -1
	for i, p := range paras {
		if isProse(p, minWords) {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	if first < 0 {
		return nil
	}
	return paras[first : last+1]
}

// cleanProse removes the sentences with links or talk about the upload. It
// returns false for a line that is no prose at all.
func cleanProse(line string) (string, bool) {
	if labelRE.MatchString(line) || strings.HasPrefix(line, "#") || durationLineRE.MatchString(line) || !strings.ContainsFunc(line, isLetter) || isList(line) {
		return "", false
	}
	if strings.ContainsRune(line, mark) && len(strings.Fields(tidyProse(line))) <= 3 {
		return "", false // the text of a link: "here", "Full size"
	}
	line = spacedDotRE.Regexp().ReplaceAllString(line, "$1.$2")
	if !hasLink(line) && !chatterRE.MatchString(line) {
		return tidyProse(line), true
	}
	var b strings.Builder
	pos := 0
	keep := func(s string) {
		if !hasLink(s) && !chatterRE.MatchString(s) {
			b.WriteString(s)
		}
	}
	for _, loc := range sentenceRE.FindAllStringIndex(line, -1) {
		keep(line[pos:loc[1]])
		pos = loc[1]
	}
	keep(line[pos:])
	out := tidyProse(b.String())
	return out, out != ""
}

func tidyProse(s string) string {
	return strings.TrimLeft(collapse(strings.ReplaceAll(s, string(mark), " ")), ":;,|=~\u00b7\u2022- ")
}

// isList recognises "blowjob, cowgirl, facial" and dotted tables.
func isList(s string) bool {
	if strings.Contains(s, "....:") || strings.Contains(s, "  :") || strings.Count(s, "|") > 2 {
		return true
	}
	items := strings.Split(strings.TrimRight(s, "., "), ",")
	if len(items) < 4 {
		return false
	}
	words := len(strings.Fields(s))
	return words <= 3*len(items) && !strings.ContainsAny(strings.TrimRight(s, "., "), ".!?")
}

// finish caps the length at a sentence or word, and refuses to return anything
// that still holds markup or a link.
func finish(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.TrimSpace(bbLeftRE.Regexp().ReplaceAllString(s, ""))
	if cut := truncate(s, maxOutput); cut != s {
		end := strings.LastIndexAny(cut, ".!?\n")
		if end < len(cut)/2 {
			end = strings.LastIndexByte(cut, ' ')
		}
		if end < 0 {
			end = len(cut) - 1
		}
		s = strings.TrimSpace(strings.ToValidUTF8(cut[:end+1], ""))
	}
	if !hasLink(s) {
		return s
	}
	// Rare: what each line hides shows only now.
	lines := strings.Split(s, "\n")
	lines = slices.DeleteFunc(lines, hasLink)
	if s = strings.TrimSpace(strings.Join(lines, "\n")); hasLink(s) {
		return ""
	}
	return s
}
