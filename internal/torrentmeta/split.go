package torrentmeta

import (
	"math/bits"
	"strings"
	"unicode/utf8"
)

// piece is a run of ASCII letters and digits.
type piece struct {
	start, end int
	hex        bool
}

// splitRuns finds hashes and keys that were cut up: hex digits in groups, and
// long words that only a line break separates. Each result is start and end.
func splitRuns(s string) [][2]int {
	var (
		found      [][2]int
		hexes, key []piece
	)
	take := func(group []piece, isHash bool) {
		if len(group) < 2 || !isHash {
			return
		}
		start, end := group[0].start, group[len(group)-1].end
		if n := len(found); n > 0 && start < found[n-1][1] {
			start = found[n-1][0]
			end = max(end, found[n-1][1])
			found = found[:n-1]
		}
		found = append(found, [2]int{start, end})
	}
	endHex := func() { take(hexes, isSplitHex(s, hexes)); hexes = hexes[:0] }
	endKey := func() { take(key, isSplitKey(s, key)); key = key[:0] }
	last := -1
	for i := 0; i < len(s); {
		if !isAlnum(s[i]) {
			i++
			continue
		}
		p := piece{start: i, hex: true}
		for ; i < len(s) && isAlnum(s[i]); i++ {
			p.hex = p.hex && isHexDigit(s[i])
		}
		p.end = i
		gap := ""
		if last >= 0 {
			gap = s[last:p.start]
		}
		last = p.end
		if len(gap) > 6 || strings.ContainsFunc(gap, func(r rune) bool { return r >= utf8.RuneSelf && r != mark }) {
			endHex()
			endKey()
		}
		// Pairs, or groups of four and more. Measurements have both.
		n := p.end - p.start
		if !p.hex || n != 2 && n < 4 || len(hexes) > 0 && (n == 2) != (hexes[0].end-hexes[0].start == 2) {
			endHex()
		}
		if p.hex && (n == 2 || n >= 4) {
			hexes = append(hexes, p)
		}
		if n < 8 || strings.Trim(gap, " \t\n"+string(mark)) != "" || !strings.Contains(gap, "\n") {
			endKey()
		}
		if n >= 8 {
			key = append(key, p)
		}
	}
	endHex()
	endKey()
	return found
}

// isSplitHex wants as many different digits as a hash has.
func isSplitHex(s string, group []piece) bool {
	n, seen := 0, uint16(0)
	for _, p := range group {
		n += p.end - p.start
		for i := p.start; i < p.end; i++ {
			seen |= 1 << strings.IndexByte("0123456789abcdef", lower(s[i]))
		}
	}
	return n >= 32 && bits.OnesCount16(seen) >= 10 && bits.OnesCount16(seen>>10) >= 3
}

func isSplitKey(s string, group []piece) bool {
	if len(group) < 2 {
		return false
	}
	joined := joinPieces(s, group[0].start, group[len(group)-1].end)
	return strings.ContainsAny(joined, "0123456789") && hasRun(joined)
}

// joinPieces is s[start:end] without what separates its pieces.
func joinPieces(s string, start, end int) string {
	return strings.Map(func(r rune) rune {
		if r < utf8.RuneSelf && isAlnum(byte(r)) {
			return r
		}
		return -1
	}, s[start:end])
}

// joinSplit puts hashes and keys that were cut up together, for the rules that
// find whole ones.
func joinSplit(s string) string {
	runs := splitRuns(s)
	if len(runs) == 0 {
		return s
	}
	var b strings.Builder
	pos := 0
	for _, r := range runs {
		b.WriteString(s[pos:r[0]])
		b.WriteString(joinPieces(s, r[0], r[1]))
		pos = r[1]
	}
	b.WriteString(s[pos:])
	return b.String()
}

func lower(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c | 0x20
	}
	return c
}

func isAlnum(c byte) bool { return isDigit(c) || lower(c) >= 'a' && lower(c) <= 'z' }

func isHexDigit(c byte) bool { return isDigit(c) || lower(c) >= 'a' && lower(c) <= 'f' }
