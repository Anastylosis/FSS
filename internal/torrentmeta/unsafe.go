package torrentmeta

import (
	"html"
	"net/url"
	"slices"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/internal/lazyre"
)

// secretNames are parameters that identify a user or a torrent. The signature
// of an image server (Expires, Signature, token) is not one of them.
const secretNames = `pass[_-]?key|auth[_-]?key|torrent[_-]?(?:pass|key)|(?:rss|api|user|secret|private|download)[_-]?key|` +
	`(?:rss|api|user|auth|access|session)[_-]?token|(?:php)?sess(?:ion)?[_-]?id|info[_-]?hash`

var (
	// addressRE is anything that works as a link: a scheme, or a host with a
	// path, port or query. A name such as "site.com" alone is not one.
	addressRE = lazyre.New(`(?i)[a-z][a-z0-9+.-]*://|\b(?:https?|hxxps?|h\*\*ps?|ftps?|wss?|udp)\s*:\s*/|//[\p{L}\p{N}_.-]+[.:/?][\p{L}\p{N}]|` +
		`\b(?:magnet|mailto):|\bbt[im]h:|` +
		`[\p{L}\p{N}_-]\.\p{L}[\p{L}\p{N}-]+(?:/[^\s/]|/$|:\d{2,5}\b|/?\?[^\s=]*=)|[\p{L}\p{N}_]\s+\.\s+\p{L}[\p{L}\p{N}-]+\s*/|` +
		`\b\d{1,3}(?:\.\d{1,3}){3}(?::\d|/)|\b[a-z][a-z0-9-]*:\d{2,5}/|[\p{L}\p{N}_]@[\p{L}\p{N}-]+\.\p{L}|` +
		`[?&][a-z][\w-]*=[^\s&]|[\w%-]=[^\s&=]+&[\w-]+=`)
	secretRE = lazyre.New(`(?i)(?:^|[^\p{L}\p{N}])(?:` + secretNames + `)\s*[=:/]\s*[^\s=:/]`)
	// "passkey is ..."
	secretWordRE = lazyre.New(`(?i)(?:^|[^\p{L}\p{N}])(?:` + secretNames + `)(?:\s+(?:is|was))?\s+([\p{L}\p{N}_-]{8,})`)
	hexRE        = lazyre.New(`(?i)[0-9a-f]{32,}|\b[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\b`)
	runRE        = lazyre.New(`[A-Za-z0-9]{32,}`)
	// The key is on the next line.
	secretEndRE = lazyre.New(`(?i)(?:^|[^\p{L}\p{N}])(?:` + strings.ReplaceAll(secretNames, "_-", " _-") + `)(?:\s+(?:is|was))?[\s:=*\x{2013}-]*$`)
	digitsRE    = lazyre.New(`[0-9]+`)

	coverSecretRE = lazyre.New(`(?i)(?:^|[^a-z0-9])(?:` + secretNames + `|sid|uid|user(?:[_-]?(?:id|name))?|pass(?:w(?:or)?d)?|pwd|secret)=|` +
		`(?:^|[^a-z0-9])(?:` + secretNames + `)[/:]|//[^/?#\s]*@`)
)

// unsafe reports whether s holds a link, a key or a hash that could lead to a
// tracker or to its user. Every text of Fields but the cover passes it.
func unsafe(s string) bool {
	return anyForm(s, func(s string) bool {
		// The plain searches only save time: every pattern needs one of these.
		return strings.ContainsAny(s, ":/@=") && (addressRE.MatchString(s) || secretRE.MatchString(s)) ||
			hasSecretWord(s) || hasHash(s)
	})
}

// anyForm tests s as it is and with its escapes undone. Text that is escaped
// more often than anybody would by accident counts as a hit.
func anyForm(s string, test func(string) bool) bool {
	for range 5 {
		if test(s) {
			return true
		}
		if v := visible(s); v != s {
			if s = v; test(s) {
				return true
			}
		}
		next := unescapePercent(html.UnescapeString(s))
		if next == s {
			return false
		}
		s = next
	}
	return true
}

// visible folds letters that only look different and drops what cannot be seen.
func visible(s string) string {
	ascii := true
	for i := 0; i < len(s) && ascii; i++ {
		ascii = s[i] < 0x80 && s[i] >= ' '
	}
	if ascii {
		return s
	}
	return strings.Map(func(r rune) rune {
		if unicode.In(r, unicode.Mn, unicode.Cf, unicode.Co) || unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, norm.NFKC.String(s))
}

func unescapePercent(s string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+2 < len(s) {
			if c, err := url.PathUnescape(s[i : i+3]); err == nil {
				b.WriteString(c)
				i += 2
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func hasSecretWord(s string) bool {
	low := strings.ToLower(s)
	if !slices.ContainsFunc([]string{"key", "pass", "token", "hash", "id"}, func(w string) bool { return strings.Contains(low, w) }) {
		return false
	}
	for _, m := range secretWordRE.FindAllStringSubmatch(s, -1) {
		if len(m[1]) >= 20 || strings.ContainsAny(m[1], "0123456789") {
			return true
		}
	}
	return false
}

func hasHash(s string) bool { return hasRun(s) || len(splitRuns(s)) > 0 }

// hasRun finds a hash or key in one piece.
func hasRun(s string) bool {
	if longestRun(s) < 32 && strings.Count(s, "-") < 4 {
		return false
	}
	if hexRE.MatchString(s) {
		return true
	}
	for _, run := range runRE.Regexp().FindAllString(s, -1) {
		if isRandom(run) {
			return true
		}
	}
	return false
}

// longestRun counts ASCII letters and digits in a row.
func longestRun(s string) int {
	most, n := 0, 0
	for i := 0; i < len(s); i++ {
		if c := s[i] | 0x20; c >= 'a' && c <= 'z' || isDigit(s[i]) {
			n++
			most = max(most, n)
		} else {
			n = 0
		}
	}
	return most
}

// isRandom tells a base32 hash or a key from words that run together. Those
// have few numbers, and mostly at the end: "HesterPrynneTheLongNightAtSeaPart2".
func isRandom(run string) bool {
	numbers := digitsRE.FindAllStringIndex(run, -1)
	inside := len(numbers) == 1 && numbers[0][0] > 0 && numbers[0][1] < len(run)
	switch {
	case strings.Trim(run, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") == "":
		return true
	case strings.Trim(run, "abcdefghijklmnopqrstuvwxyz234567") == "":
		return len(numbers) > 1 || inside
	}
	return len(numbers) > 2
}

var (
	spacedLinkRE = lazyre.New(`(?i)(?:\b(?:https?|hxxps?|ftps?)\s*:\s*/\s*/?|(?:^|\s)//|\b(?:magnet|mailto)\s*:|\bwww\.)\s*\S*`)
	hashOnlyRE   = lazyre.New(`(?i)[0-9a-z]{32,}`)
)

// dropUnsafe removes the words that are unsafe and keeps the rest.
func dropUnsafe(s string) string {
	s = replaceFunc(spacedLinkRE, s, func(m []string) string { return " " + brackets(m[0]) + " " })
	s = joinSplit(s)
	if !unsafe(s) {
		return s
	}
	var words []string
	for _, w := range strings.Fields(s) {
		if unsafe(w) {
			// "Some_Title_<hash>.mp4" is still a title without the hash.
			rest := replaceFunc(hashOnlyRE, w, func(m []string) string {
				if hasHash(m[0]) {
					return ""
				}
				return m[0]
			})
			if rest == w || unsafe(rest) || strings.ContainsAny(rest, "=/:%&?") {
				rest = brackets(w)
			}
			w = rest
		}
		if w != "" {
			words = append(words, w)
		}
	}
	// What is left takes several words: "passkey : ABC", "site . example / x".
	for n := 2; n <= 6; n++ {
		for i := 0; i+n <= len(words); {
			if unsafe(strings.Join(words[i:i+n], " ")) {
				words = append(words[:i], words[i+n:]...)
				i = max(0, i-n)
				continue
			}
			i++
		}
	}
	if s = strings.Join(words, " "); unsafe(s) {
		return ""
	}
	return s
}

// brackets keeps the bracket that a removed word opened or closed.
func brackets(w string) string {
	for _, pair := range []string{"[]", "()", "{}"} {
		open, end := strings.Count(w, pair[:1]), strings.Count(w, pair[1:])
		if open > end && strings.HasPrefix(w, pair[:1]) {
			return pair[:1]
		}
		if end > open && strings.HasSuffix(w, pair[1:]) {
			return pair[1:]
		}
	}
	return ""
}

// guard is the last look at everything FromTorrent and FromFileName return.
func guard(f *Fields) {
	f.Title = strings.TrimSpace(dropUnsafe(f.Title))
	if unsafe(f.Studio) {
		f.Studio = ""
	}
	if unsafe(f.Description) {
		f.Description = ""
	}
	for _, list := range []*[]string{&f.Performers, &f.Tags, &f.Possible, &f.Ambiguous} {
		var safe []string
		for _, s := range *list {
			if !unsafe(s) {
				safe = append(safe, s)
			}
		}
		*list = safe
	}
}

// coverParams are the parameters a cover link may keep: those that choose the
// size and format of a picture, and the signature of an image server.
var coverParams = wordSet(`w h width height size fit crop q quality fm format auto dpr v ver version
	expires expire exp e signature sig sign token hash md5 st hmac policy key-pair-id
	x-amz-algorithm x-amz-credential x-amz-date x-amz-expires x-amz-security-token x-amz-signature x-amz-signedheaders
	x-goog-algorithm x-goog-credential x-goog-date x-goog-expires x-goog-signature x-goog-signedheaders
	se sp sv sr spr skoid sktid skt ske sks skv`)

var pictureRE = lazyre.New(`(?i)\.(?:jpe?g|jfif|png|gif|webp|avif|bmp)$`)

// coverURL returns an ordinary web link without a user or a tracker's key. Other
// parameters than coverParams are cut off a picture; any other link with them is
// a page or a script, and refused.
func coverURL(s string) string {
	s = strings.TrimSpace(s)
	u, err := url.Parse(s)
	if err != nil || u.Hostname() == "" || u.User != nil || len(s) > 2048 {
		return ""
	}
	if scheme := strings.ToLower(u.Scheme); scheme != "http" && scheme != "https" {
		return ""
	}
	if anyForm(s, coverSecretRE.MatchString) {
		return ""
	}
	var params []string
	for p := range strings.SplitSeq(u.RawQuery, "&") {
		name, value, _ := strings.Cut(p, "=")
		if coverParams[strings.ToLower(name)] && value != "" && !strings.Contains(value, ";") {
			params = append(params, p)
		} else if p != "" && !pictureRE.MatchString(u.Path) {
			return ""
		}
	}
	u.RawQuery, u.ForceQuery = strings.Join(params, "&"), false
	u.Fragment, u.RawFragment = "", ""
	return u.String()
}
