package parseutil

import (
	"math"
	"strconv"
	"strings"
)

const maxDurationSeconds = 24 * 3600 // 24 hours; anything beyond is garbage input

// ParseDurationColon parses colon-separated durations like "MM:SS" or
// "HH:MM:SS" and returns the total seconds. At most three parts; the last may
// carry a decimal fraction ("12:34.5"), which is rounded to whole seconds.
// A part that is not a number, or a minute/second part of 60 or more, makes the
// whole input unparseable. Returns 0 for empty, unparseable or over-24h input.
func ParseDurationColon(s string) int {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) > 3 {
		return 0
	}
	total := 0
	for i, p := range parts {
		p = strings.TrimSpace(p)
		var n int
		if i == len(parts)-1 && strings.Contains(p, ".") {
			f, ok := parseDecimal(p)
			if !ok || f >= maxDurationSeconds || (i > 0 && f >= 60) {
				return 0
			}
			n = int(math.Round(f))
		} else {
			var err error
			n, err = strconv.Atoi(p)
			if err != nil || n < 0 || n > maxDurationSeconds || (i > 0 && n >= 60) {
				return 0
			}
		}
		total = total*60 + n
		if total > maxDurationSeconds {
			return 0
		}
	}
	return total
}

// ParseDurationISO parses ISO 8601 durations like "PT1H2M3S" and returns the
// total seconds. Input case is ignored. Each component may carry a decimal
// fraction ("PT1.5M"); the total is rounded to whole seconds. Returns 0 for
// empty or unparseable input.
//
// Only the time components (H/M/S) are understood. The date part of a duration
// ("P1DT2H") is skipped, so the result covers the time part only — no FSS
// scraper has been seen to emit one, and guessing at day arithmetic would turn a
// visibly wrong number into a plausibly wrong one.
func ParseDurationISO(s string) int {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return 0
	}
	// Uppercase *before* trimming the prefix. The other order silently mangles
	// any lowercase input: "pt45s" failed the TrimPrefix, became "PT45S", and the
	// seconds parse then read "PT45" and returned 0 — the whole duration lost,
	// not merely the hours. Feeds are inconsistent about the case of these
	// literals, and a zero duration is not validated anywhere downstream.
	s = strings.ToUpper(s)
	if strings.HasPrefix(s, "P") {
		i := strings.Index(s, "T")
		if i < 0 {
			return 0
		}
		s = s[i+1:]
	}

	var total float64
	if i := strings.Index(s, "H"); i >= 0 {
		if f, ok := parseDecimal(s[:i]); ok && f > 0 && f <= 24 {
			total += f * 3600
		}
		s = s[i+1:]
	}
	if i := strings.Index(s, "M"); i >= 0 {
		if f, ok := parseDecimal(s[:i]); ok && f > 0 && f <= 1440 {
			total += f * 60
		}
		s = s[i+1:]
	}
	if i := strings.Index(s, "S"); i >= 0 {
		if f, ok := parseDecimal(s[:i]); ok && f > 0 && f <= maxDurationSeconds {
			total += f
		}
	}
	if total > maxDurationSeconds {
		return 0
	}
	return int(math.Round(total))
}

// parseDecimal parses digits with an optional decimal point.
func parseDecimal(s string) (float64, bool) {
	if !isDecimal(s) {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	return f, err == nil
}

func isDecimal(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < '0' || r > '9') && r != '.' {
			return false
		}
	}
	return true
}
