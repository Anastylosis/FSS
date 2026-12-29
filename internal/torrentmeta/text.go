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

var linkRE = lazyre.New(`(?i)(?:[a-z][a-z0-9+.-]{1,20}://|www\.|magnet:|mailto:)[^\s<>"\]]*`)

// plainText drops what could hide a link or a mark: invalid UTF-8, control,
// format and private-use runes.
func plainText(s string) string {
	s = html.UnescapeString(strings.ToValidUTF8(s, " "))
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
	s = truncate(s, 8*maxLine)
	s = linkRE.Regexp().ReplaceAllString(plainText(s), " ")
	return strings.TrimSpace(truncate(collapse(s), maxLine))
}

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
