package torrentmeta

import (
	"strings"

	"github.com/Anastylosis/FSS/internal/lazyre"
)

// maxDescription caps the input, in bytes.
const maxDescription = 256 << 10

const (
	maxTagName = 16
	maxTagArg  = 2048
)

// markup lists the BBCode tags that are removed. Tags in dropped lose their
// contents too, blocks start a new line.
var (
	inline = wordSet(`b i u s size color colour font url email anchor tip bg highlight plain important
		sub sup glow shadow noparse nobbcode acronym abbr user artist h5v left right`)
	blocks = wordSet(`center align justify quote spoiler hide hidden table tr th list ul ol li * br hr
		indent pre code box fieldset legend mediainfo nfo heading title h1 h2 h3 h4 h5 h6 p div cast info
		details plot screens description tabs tab column columns row #`)
	dropped = wordSet(`img image imgnm imgsize thumb thumbnail video youtube media audio flash torrent
		collage gallery smiley emoji`)
	headingTags = wordSet(`cast info details plot screens description`)
)

var htmlRE = lazyre.New(`(?i)</?([a-z][a-z0-9]{0,15})(?:\s[^<>\n]*)?/?>`)

// stripMarkup removes BBCode and HTML and leaves lines of plain text, with a
// mark where a link or picture was. It reads the input once, front to back.
func stripMarkup(s string) string {
	if len(s) > maxDescription {
		s = s[:maxDescription]
		s = s[:max(0, strings.LastIndexAny(s, " \n"))]
	}
	s = plainText(s)
	s = replaceFunc(htmlRE, s, func(m []string) string {
		switch strings.ToLower(m[1]) {
		case "b", "i", "u", "em", "strong", "span", "font", "small":
			return ""
		case "a", "img":
			return string(mark)
		}
		return "\n"
	})

	var b strings.Builder
	b.Grow(len(s))
	lineStart := 0 // in b
	write := func(t string) {
		b.WriteString(t)
		if strings.HasSuffix(t, "\n") {
			lineStart = b.Len()
		}
	}
	closing := newClosers(s)
	for i := 0; i < len(s); {
		if s[i] != '[' {
			n := strings.IndexAny(s[i:], "[\n")
			switch {
			case n < 0:
				n = len(s) - i
			case s[i+n] == '\n':
				n++
			}
			write(s[i : i+n])
			i += n
			continue
		}
		t, size := readTag(s[i:])
		if size == 0 {
			b.WriteByte('[')
			i++
			continue
		}
		i += size
		switch {
		case dropped[t.name]:
			b.WriteRune(mark)
			if !t.closes {
				i = closing.after(t.name, i)
			}
		case t.name == "td":
			write("\t")
		case t.alone() && headingTags[t.name]:
			write("\n[" + t.name + "]\n")
		case blocks[t.name]:
			write("\n")
		case t.name == "url" && !t.closes:
			b.WriteRune(mark)
		case t.closes && (t.name == "b" || t.name == "size" || t.name == "u"):
			// "[b]Description[/b] text" is a heading and its text.
			if b.Len()-lineStart < 60 && headingOf(b.String()[lineStart:]) != noHeading {
				write("\n")
			}
		}
	}
	return b.String()
}

type bbTag struct {
	name   string
	closes bool
	arg    bool
}

func (t bbTag) alone() bool { return !t.closes && !t.arg }

// readTag reads the tag that s starts with. size is zero if it is no tag.
func readTag(s string) (t bbTag, size int) {
	i := 1
	if i < len(s) && s[i] == '/' {
		t.closes = true
		i++
	}
	start := i
	for i < len(s) && i-start < maxTagName && isTagByte(s[i]) {
		i++
	}
	t.name = strings.ToLower(s[start:i])
	known := inline[t.name] || blocks[t.name] || dropped[t.name] || t.name == "td"
	if i >= len(s) || t.name == "" {
		return t, 0
	}
	switch s[i] {
	case ']':
		if known || t.closes {
			return t, i + 1
		}
		return t, 0
	case '=', ' ', ':':
		if !known {
			return t, 0
		}
	case '\n', '[':
		if known {
			return t, i
		}
		return t, 0
	default:
		return t, 0
	}
	t.arg = true
	// Without its bracket, only the word that belongs to the tag goes.
	word, depth, inner := -1, 0, -1
	for j := i; j < len(s) && j-i < maxTagArg; j++ {
		switch s[j] {
		case ']':
			if depth == 0 {
				return t, j + 1
			}
			depth--
			inner = j + 1
		case '[', '\n':
			// A link may have brackets of its own: "[url=https://site.test/?id=[1]]".
			if s[j] == '[' && word < 0 && s[i] == '=' && !startsTag(s[j:]) {
				depth++
				continue
			}
			if word < 0 {
				word = j
			}
			if inner >= 0 && inner < word {
				word = inner
			}
			return t, word
		case ' ':
			if word < 0 && j > i {
				word = j
			}
		}
	}
	if word < 0 {
		word = min(len(s), i+maxTagArg)
	}
	if inner >= 0 && inner < word {
		word = inner
	}
	return t, word
}

// startsTag reports whether s starts with "[b", "[/url" or the like.
func startsTag(s string) bool {
	s = strings.TrimPrefix(s[1:], "/")
	n := 0
	for n < len(s) && n < maxTagName && isTagByte(s[n]) {
		n++
	}
	name := strings.ToLower(s[:n])
	return inline[name] || blocks[name] || dropped[name] || name == "td"
}

func isTagByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '*' || c == '#'
}

// closers finds the end of a tag's contents. It remembers what it found, so
// that many unclosed tags do not each search the whole text.
type closers struct {
	text string
	next map[string]int
}

func newClosers(s string) *closers {
	return &closers{text: s, next: map[string]int{}}
}

// after returns where the text goes on after the tag's contents. Without a
// closing tag nearby that is the next space.
func (c *closers) after(name string, pos int) int {
	const longest = 4096
	end := "[/" + name + "]"
	at, ok := c.next[name]
	if !ok || at >= 0 && at < pos {
		at = indexFold(c.text, end, pos)
		c.next[name] = at
	}
	if at >= 0 && at-pos <= longest {
		return at + len(end)
	}
	if n := strings.IndexAny(c.text[pos:], " \n\t["); n >= 0 {
		return pos + n
	}
	return len(c.text)
}

func indexFold(s, sub string, pos int) int {
	for i := pos; ; i++ {
		n := strings.IndexByte(s[i:], '[')
		if n < 0 || i+n+len(sub) > len(s) {
			return -1
		}
		if i += n; strings.EqualFold(s[i:i+len(sub)], sub) {
			return i
		}
	}
}
