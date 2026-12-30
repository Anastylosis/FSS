package works

import (
	"html"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// title is a title reduced to what two spellings of it share.
type title struct {
	words []string
	// hidden is true when the store starred out part of it, so that it equals
	// no other title.
	hidden bool
}

var (
	formatWord = map[string]bool{
		"mp4": true, "wmv": true, "mov": true, "avi": true, "mkv": true, "m4v": true, "mpg": true, "mpeg": true,
		"flv": true, "webm": true, "hd": true, "fullhd": true, "sd": true, "hq": true, "fhd": true, "uhd": true, "qhd": true,
		"2k": true, "4k": true, "5k": true, "6k": true, "8k": true,
		"hevc": true, "x264": true, "x265": true, "h264": true, "h265": true,
	}
	reFormat   = regexp.MustCompile(`^(\d{3,4}[pi]([2-6][045])?|\dk[2-6][045]|\d{2,3}fps|\d{3,4}x\d{3,4})$`)
	reLines    = regexp.MustCompile(`^\d{3,4}[pi]$`)
	frameRates = map[string]bool{"24": true, "25": true, "30": true, "50": true, "60": true}
	formatNoun = map[string]bool{"version": true, "format": true, "quality": true}

	partWord = map[string]string{"part": "part", "pt": "part", "episode": "episode", "ep": "episode", "volume": "volume", "vol": "volume"}
	ordinal  = map[string]string{
		"i": "1", "ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9", "x": "10",
		"one": "1", "two": "2", "three": "3", "four": "4", "five": "5", "six": "6", "seven": "7", "eight": "8", "nine": "9", "ten": "10",
	}
)

func isApostrophe(r rune) bool { return strings.ContainsRune("'`´‘’‛ʼʹ′＇", r) }

// parseTitle reads a title. Entities are decoded twice, as stores escape some
// titles twice, and before punctuation goes, which would break them.
func parseTitle(s string) title {
	s = html.UnescapeString(html.UnescapeString(s))
	t := title{hidden: starredOut(s)}

	var b strings.Builder
	b.Grow(len(s))
	latin, letter := false, false
	for _, r := range s {
		if isApostrophe(r) {
			continue // before NFKD, which turns some of them into a space
		}
		folded := string(r)
		if r >= utf8.RuneSelf {
			folded = norm.NFKD.String(folded)
		}
		for _, d := range folded {
			d = unicode.ToLower(d)
			switch {
			case unicode.Is(unicode.Cf, d), isApostrophe(d):
			case unicode.IsMark(d):
				// One without a letter belongs to an emoji. An accent goes, but
				// in many scripts a mark is a vowel or makes another letter.
				if letter && !latin && !unicode.Is(unicode.Me, d) && !unicode.Is(unicode.Variation_Selector, d) {
					b.WriteRune(d)
				}
			case unicode.IsLetter(d), unicode.IsDigit(d):
				latin, letter = unicode.Is(unicode.Latin, d), unicode.IsLetter(d)
				b.WriteRune(d)
			case d == '&', d == '+':
				b.WriteString(" and ")
				latin, letter = false, false
			default:
				b.WriteByte(' ')
				latin, letter = false, false
			}
		}
	}
	t.words = canonicalWords(stripFormat(strings.Fields(b.String())))
	return t
}

// starredOut reports a word hidden behind asterisks: a run of them, or one
// inside a word.
func starredOut(s string) bool {
	if strings.Contains(s, "**") {
		return true
	}
	for i := range len(s) {
		if s[i] != '*' || i == 0 || i == len(s)-1 {
			continue
		}
		before, _ := utf8.DecodeLastRuneInString(s[:i])
		after, _ := utf8.DecodeRuneInString(s[i+1:])
		if unicode.IsLetter(before) && unicode.IsLetter(after) {
			return true
		}
	}
	return false
}

// stripFormat drops the format, resolution and quality words at the end. A
// title of nothing else is kept as it is.
func stripFormat(w []string) []string {
	n := len(w)
	for n > 0 {
		last := w[n-1]
		switch {
		case formatWord[last] || reFormat.MatchString(last):
			n--
			if last == "hd" && n > 0 && (w[n-1] == "full" || w[n-1] == "ultra") {
				n--
			}
		case n > 1 && frameRates[last] && reLines.MatchString(w[n-2]):
			n -= 2
		case n > 1 && w[n-2] == "h" && (last == "264" || last == "265"):
			n -= 2
		case n > 1 && last == "definition" && w[n-2] == "high":
			n -= 2
		case n > 1 && formatNoun[last] && (formatWord[w[n-2]] || reFormat.MatchString(w[n-2])):
			n--
		default:
			return w[:n]
		}
	}
	return w
}

// canonicalWords writes part numbers one way: "Pt. II" and "part 2" are the
// same part, and no two parts become equal.
func canonicalWords(w []string) []string {
	out := slices.Clone(w)
	for i := range out {
		if i+1 < len(out) && partWord[out[i]] != "" {
			next := out[i+1]
			if o, ok := ordinal[next]; ok {
				next = o
			}
			if allDigits(next) {
				out[i], out[i+1] = partWord[out[i]], next
			}
		}
		if allDigits(out[i]) {
			if out[i] = strings.TrimLeft(out[i], "0"); out[i] == "" {
				out[i] = "0"
			}
		}
	}
	return out
}

func allDigits(s string) bool {
	for i := range len(s) {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return s != ""
}

// joinWords is the key two titles are compared by. Stores differ in where they
// put spaces and hyphens, so there are none, except between two numbers.
func joinWords(w []string) string {
	var b strings.Builder
	for i, s := range w {
		if i > 0 && allDigits(s[:1]) && allDigits(w[i-1][len(w[i-1])-1:]) {
			b.WriteByte(' ')
		}
		b.WriteString(s)
	}
	return b.String()
}

func (t title) key() string {
	if t.hidden {
		return ""
	}
	return joinWords(t.words)
}

// distinctive reports whether words say enough to name one work by themselves.
// Chinese and Japanese put no spaces, and say more with each character.
func distinctive(w []string) bool {
	n := 0
	for _, s := range w {
		for _, r := range s {
			switch {
			case unicode.IsMark(r):
			case unicode.Is(unicode.Han, r):
				n += 3
			case r >= 0x3040 && r <= 0x30ff: // kana
				n += 2
			default: // a Korean syllable is two or three of these by now
				n++
			}
		}
	}
	return n >= 14 || len(w) >= 2 && n >= 8
}

var kin = map[string]bool{
	"mom": true, "mommy": true, "mother": true, "mum": true, "mummy": true, "dad": true, "daddy": true, "father": true,
	"son": true, "daughter": true, "sister": true, "sis": true, "brother": true, "bro": true, "sibling": true,
	"aunt": true, "auntie": true, "uncle": true, "cousin": true, "niece": true, "nephew": true,
	"grandma": true, "grandmother": true, "grandpa": true, "grandfather": true, "parent": true, "family": true,
}

func isKin(w string) bool { return kin[w] || kin[strings.TrimSuffix(w, "s")] }

// withoutStep drops the "step" some stores put before family words.
func withoutStep(w []string) []string {
	out := make([]string, 0, len(w))
	for i, s := range w {
		if s == "step" && i+1 < len(w) && isKin(w[i+1]) {
			continue
		}
		if rest, ok := strings.CutPrefix(s, "step"); ok && isKin(rest) {
			s = rest
		}
		out = append(out, s)
	}
	return out
}

var (
	accentedScripts = []*unicode.RangeTable{unicode.Cyrillic, unicode.Greek, unicode.Arabic, unicode.Hebrew}
	numbered        = map[string]bool{"part": true, "episode": true, "volume": true, "chapter": true}
)

// looseKey is a title without the word before a part number, how many parts
// there are, and all accents. Two works can have the same, so it only ever
// raises a doubt.
func looseKey(w []string) string {
	var out []string
	for i := 0; i < len(w); i++ {
		s, next := looseWord(w[i]), ""
		if i+1 < len(w) {
			next = w[i+1]
		}
		_, counts := ordinal[next]
		switch {
		case numbered[s] && (counts || allDigits(next)):
			continue
		case i > 0 && (i == len(w)-1 || next == "of" || numbered[w[i-1]]) && ordinal[s] != "":
			s = ordinal[s]
		}
		out = append(out, s)
		if allDigits(s) && next == "of" && i+2 < len(w) && (allDigits(w[i+2]) || ordinal[w[i+2]] != "") {
			i += 2
		}
	}
	return joinWords(out)
}

func looseWord(s string) string {
	accented := false
	return strings.Map(func(r rune) rune {
		if unicode.IsMark(r) {
			if accented {
				return -1
			}
			return r
		}
		accented = unicode.In(r, accentedScripts...)
		return r
	}, s)
}

// nameKey compares people and studios.
func nameKey(s string) string {
	var b strings.Builder
	for _, r := range parseTitle(s).words {
		b.WriteString(r)
	}
	return b.String()
}

// peelNames drops the names a title starts with, joined by "and" or not. It
// returns nil when it starts with none or is nothing else.
func peelNames(w []string, names []string) []string {
	rest := w
	for len(rest) > 0 {
		n := 0
		for _, name := range names {
			n = max(n, namePrefix(rest, name))
		}
		if n == 0 {
			break
		}
		rest = rest[n:]
		if len(rest) > 1 && rest[0] == "and" && namePrefixAny(rest[1:], names) {
			rest = rest[1:]
		}
	}
	if len(rest) == 0 || len(rest) == len(w) {
		return nil
	}
	return rest
}

func namePrefixAny(w, names []string) bool {
	return slices.ContainsFunc(names, func(n string) bool { return namePrefix(w, n) > 0 })
}

// namePrefix is how many words of w spell name, a nameKey, from the start.
func namePrefix(w []string, name string) int {
	for i, s := range w {
		if !strings.HasPrefix(name, s) {
			return 0
		}
		if name = name[len(s):]; name == "" {
			return i + 1
		}
	}
	return 0
}
