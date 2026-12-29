package torrentmeta

import (
	"html"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/internal/lazyre"
)

// maxLine caps a title or file name, in runes.
const maxLine = 500

// mark is a private-use rune that stands for something removed from a text.
// Input is cleared of private-use runes first.
const mark = '\uE000'

// escapeRE is a terminal escape sequence, such as a colour.
var escapeRE = lazyre.New(`(?:\x1b\[|\x{9b})[0-?]*[ -/]*[@-~]`)

// plainText drops what could hide a link or a mark: invalid UTF-8, control,
// format and private-use runes.
func plainText(s string) string {
	s = html.UnescapeString(strings.ToValidUTF8(s, " "))
	s = escapeRE.Regexp().ReplaceAllString(s, "")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r':
			return -1
		case unicode.In(r, unicode.Cf, unicode.Co) || r == unicode.ReplacementChar:
			return -1
		case unicode.IsControl(r):
			return ' '
		}
		return r
	}, norm.NFC.String(s))
}

func cleanLine(s string) string {
	// Cut before the work, with room for entities and runes of any length.
	s = dropUnsafe(plainText(cutAtSpace(s, 8*maxLine)))
	return strings.TrimSpace(cutAtSpace(collapse(s), maxLine))
}

// cutAtSpace truncates without leaving half a word, which could be the half of
// a link or hash that is no longer recognised.
func cutAtSpace(s string, runes int) string {
	cut := truncate(s, runes)
	if cut == s {
		return s
	}
	if i := strings.LastIndexAny(cut, " \t\n"); i > 0 {
		return cut[:i]
	}
	if unsafe(s[:min(len(s), 4*len(cut))]) {
		return ""
	}
	return cut
}

// trimName cuts punctuation around a name. The full stop of an initial and a
// closing bracket stay.
func trimName(s string) string {
	s = strings.TrimLeftFunc(s, notWord)
	t := strings.TrimRightFunc(s, notWord)
	rest := s[len(t):]
	switch {
	case strings.HasPrefix(rest, ".") && initialRE.MatchString(t):
		return t + "."
	case strings.HasPrefix(rest, ")") && strings.Contains(t, "("):
		return t + ")"
	}
	return t
}

func notWord(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && !unicode.IsMark(r) }

func truncate(s string, runes int) string {
	n := 0
	for i := range s {
		if n == runes {
			return s[:i]
		}
		n++
	}
	return s
}

var initialRE = lazyre.New(`(?:^|[\s.])\p{L}$`)

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

// key folds case, accents and punctuation: "Zoë O'Hara" is "zoe ohara".
func key(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range norm.NFKD.String(strings.ToLower(s)) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			if gap && b.Len() > 0 {
				b.WriteByte(' ')
			}
			gap = false
			b.WriteRune(r)
		case unicode.IsMark(r) || r == '\'' || r == '\u2019' || r == '`':
		default:
			gap = true
		}
	}
	return b.String()
}

func squash(s string) string { return strings.ReplaceAll(key(s), " ", "") }

// countWords counts words that contain a letter. Scripts written without
// spaces count one word for two characters.
func countWords(s string) int {
	n, dense := 0, 0
	for _, w := range strings.Fields(key(s)) {
		if strings.ContainsFunc(w, unicode.IsLetter) {
			n++
		}
		for _, r := range w {
			if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul, unicode.Thai) {
				dense++
			}
		}
	}
	return max(n, dense/2)
}

// nameCase gives a name written in one case ordinary capitals.
func nameCase(s string) string {
	if s != strings.ToLower(s) && (s != strings.ToUpper(s) || len([]rune(s)) < 4) {
		return s
	}
	start := true
	return strings.Map(func(r rune) rune {
		was := start
		start = !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '\'' && r != '\u2019'
		if was {
			return unicode.ToUpper(r)
		}
		return unicode.ToLower(r)
	}, s)
}
