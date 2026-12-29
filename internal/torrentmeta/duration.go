package torrentmeta

import (
	"strings"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/parseutil"
)

const (
	maxDuration = 24 * 3600
	// longestHours is the most hours that "2:30" could plausibly mean. Above it,
	// the first number must be minutes.
	longestHours = 6
)

var (
	durationRE = lazyre.New(`(?i)(?:^|[^\p{L}\p{N}_])(source |original )?(?:duration|length|run ?time|running time|play ?time)[\s:=.*\x{E000}\x{2010}-\x{2015}-]{1,60}` +
		`(?:(\d{1,2}:\d{2}:\d{2})(?:[.,]\d+)?|(\d{1,3}:\d{2})(?:[.,]\d+)?( ?h\w*| ?m\w*)?` +
		`|(\d{1,4} ?(?:h|m|s)[^\n]{0,40}))`)
	unitRE = lazyre.New(`(?i)(\d{1,4}) ?(hours?|hrs?|h|minutes?|mins?|mn|ms|m|seconds?|secs?|s)(?:[^\p{L}]|$)`)
)

// findDuration returns the labelled duration in seconds, or zero when there is
// none or the labels disagree. Tracks of one file may differ by two seconds.
func findDuration(text string) (sec int, exact bool) {
	pos := 0
	re := durationRE.Regexp()
	for pos < len(text) {
		m := re.FindStringSubmatchIndex(text[pos:])
		if m == nil {
			break
		}
		group := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return text[pos+m[2*i] : pos+m[2*i+1]]
		}
		var got int
		gotExact := true
		switch {
		case group(1) != "": // MediaInfo's length of the material before editing
		case group(2) != "":
			got = parseutil.ParseDurationColon(group(2))
		case group(3) != "":
			got, gotExact = shortClock(group(3), strings.ToLower(strings.TrimSpace(group(4))))
			if got == 0 {
				return 0, false
			}
		default:
			got, gotExact = units(group(5))
		}
		pos += m[1]
		if got <= 0 || got > maxDuration {
			continue
		}
		switch {
		case sec == 0:
			sec, exact = got, gotExact
		case exact && gotExact:
			if abs(sec-got) > 2 {
				return 0, false
			}
		case abs(sec-got) >= 60:
			return 0, false
		case gotExact:
			sec, exact = got, true
		}
	}
	return sec, exact
}

func abs(n int) int { return max(n, -n) }

// shortClock reads "12:34". A small first number may be hours or minutes, so
// without a unit it gives nothing.
func shortClock(s, unit string) (sec int, exact bool) {
	a, b, _ := strings.Cut(s, ":")
	x, y := atoi(a), atoi(b)
	switch {
	case y > 59:
		return 0, false
	case strings.HasPrefix(unit, "h"):
		return x*3600 + y*60, false
	case strings.HasPrefix(unit, "m"), x > longestHours:
		return x*60 + y, true
	}
	return 0, false
}

func units(s string) (sec int, exact bool) {
	s, _, _ = strings.Cut(s, "\n")
	// "27min42sec": let every number start a word.
	var b strings.Builder
	digit := false
	for _, r := range s {
		d := r >= '0' && r <= '9'
		if d && !digit {
			b.WriteByte(' ')
		}
		digit = d
		b.WriteRune(r)
	}
	seen := ""
	for _, m := range unitRE.FindAllStringSubmatch(b.String(), 4) {
		unit := strings.ToLower(m[2])
		if unit == "ms" {
			break
		}
		if strings.Contains(seen, unit[:1]) {
			break
		}
		seen += unit[:1]
		switch unit[0] {
		case 'h':
			sec += 3600 * atoi(m[1])
		case 'm':
			sec += 60 * atoi(m[1])
		case 's':
			sec += atoi(m[1])
			exact = true
		}
	}
	return sec, exact
}
