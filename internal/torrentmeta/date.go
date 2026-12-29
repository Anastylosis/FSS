package torrentmeta

import (
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/lazyre"
	"github.com/Anastylosis/FSS/parseutil"
)

const oldestYear = 1970

// now is replaced in tests. It bounds a date when the torrent has none.
var now = time.Now

var (
	dateRE = lazyre.New(`(?i)(^|[^\p{L}\p{N}])[(\[*]*(?:` +
		`(\d{4})([-.])(\d{1,2})([-.])(\d{1,2})` +
		`|(\d{2})\.(\d{2})\.(\d{2})` +
		`|((?:jan(?:uary)?|feb(?:ruary)?|mar(?:ch)?|apr(?:il)?|may|june?|july?|aug(?:ust)?|sept?(?:ember)?|oct(?:ober)?|nov(?:ember)?|dec(?:ember)?)\.? \d{1,2}(?:st|nd|rd|th)?,? \d{4})` +
		`)[)\]*]*`)
	// sceneRE is the release form Studio.YY.MM.DD.Name.Title, whose order is fixed.
	sceneRE = lazyre.New(`^([A-Za-z0-9]+)\.\d{2}\.\d{2}\.\d{2}\.[A-Za-z][^ ]*$`)
)

// takeDate replaces every full date in s by a mark that is a segment of its
// own, and returns the date. Two different dates, or one that cannot be right,
// give none.
func takeDate(s string, created time.Time, ordered bool) (string, time.Time) {
	var (
		out   strings.Builder
		found time.Time
		bad   bool
		pos   int
	)
	re := dateRE.Regexp()
	for pos < len(s) {
		m := re.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		end := pos + m[1]
		if end < len(s) && s[end] >= '0' && s[end] <= '9' { // a longer number
			out.WriteString(s[pos:end])
			pos = end
			continue
		}
		group := func(i int) string {
			if m[2*i] < 0 {
				return ""
			}
			return s[pos+m[2*i] : pos+m[2*i+1]]
		}
		var d time.Time
		var ok bool
		switch {
		case group(2) != "":
			ok = group(3) == group(5)
			if ok {
				d, ok = makeDate(atoi(group(2)), atoi(group(4)), atoi(group(6)))
			}
		case group(7) != "":
			d, ok = shortDate(atoi(group(7)), atoi(group(8)), atoi(group(9)), created, ordered)
		default:
			text := strings.ReplaceAll(strings.ReplaceAll(parseutil.StripOrdinalSuffix(group(10)), ",", ""), ".", "")
			text = strings.Replace(strings.ToLower(text), "sept ", "sep ", 1)
			var err error
			d, err = parseutil.TryParseDate(text, "January 2 2006", "Jan 2 2006")
			ok = err == nil
		}
		ok = ok && plausible(d, created)
		if !ok || !found.IsZero() && !found.Equal(d) {
			bad = true
		} else {
			found = d
		}
		out.WriteString(s[pos : pos+m[3]])
		out.WriteString(" | " + string(mark) + " | ")
		pos = end
	}
	out.WriteString(s[pos:])
	if bad {
		found = time.Time{}
	}
	return out.String(), found
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func makeDate(y, m, d int) (time.Time, bool) {
	t := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC)
	return t, t.Year() == y && int(t.Month()) == m && t.Day() == d
}

// plausible allows one day over the limit for time zones.
func plausible(d, created time.Time) bool {
	return d.Year() >= oldestYear && !d.After(latest(created))
}

func latest(created time.Time) time.Time {
	if created.IsZero() {
		created = now()
	}
	return created.UTC().Add(24 * time.Hour)
}

// shortDate reads YY.MM.DD. The same digits may be a day-first or US date. They
// are taken as YY.MM.DD if no such reading is possible, if the form fixes the
// order, or if that reading is the closest to the torrent's own date.
func shortDate(a, b, c int, created time.Time, ordered bool) (time.Time, bool) {
	d, ok := makeDate(2000+a, b, c)
	if !ok || !plausible(d, created) {
		return time.Time{}, false
	}
	if ordered {
		return d, true
	}
	for _, md := range [][2]int{{b, a}, {a, b}} {
		other, ok := makeDate(2000+c, md[0], md[1])
		if !ok || !plausible(other, created) || other.Equal(d) {
			continue
		}
		if created.IsZero() || !other.Before(d) {
			return time.Time{}, false
		}
	}
	return d, true
}
