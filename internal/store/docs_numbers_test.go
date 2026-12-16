package store

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

var storeNumberWords = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7,
	"eight": 8, "nine": 9, "ten": 10, "eleven": 11, "twelve": 12, "thirteen": 13,
}

func storeDocInt(t *testing.T, file, s string) int {
	t.Helper()
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	n, ok := storeNumberWords[strings.ToLower(s)]
	if !ok {
		t.Fatalf("%s: %q is not a number this test reads", file, s)
	}
	return n
}

// TestDocsNumbersMatchCode pins the store numbers that docs quote.
func TestDocsNumbersMatchCode(t *testing.T) {
	freshTables := func() int {
		s := newTestDB(t)
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	cases := []struct {
		file, phrase string
		re           string
		want         func() int
	}{
		{"docs/storage.md", "after the <N> s busy timeout", `after the\s+(\d+) s busy timeout`, func() int { return busyTimeoutMS / 1000 }},
		{"docs/storage.md", "with a <N> ms busy timeout", `with a\s+(\d+) ms busy timeout`, func() int { return int(checkpointWait.Milliseconds()) }},
		{"docs/metadata.md", "The newest <N> runs per studio are kept", `newest (\d+) runs per studio are kept`, func() int { return RunsKeptPerStudio }},
		{"docs/metadata.md", "a few more than <N>", `a few more\s+than (\d+)\.`, func() int { return RunsKeptPerStudio }},
		{"docs/usage.md", "the newest <N> rows per studio are kept", `newest (\d+) rows per studio are kept`, func() int { return RunsKeptPerStudio }},
		{"docs/usage.md", "<Twelve> tables in a new database (three core", `(\w+) tables in a new database \(three core`, freshTables},
	}
	for _, c := range cases {
		b, err := os.ReadFile(filepath.Join("..", "..", c.file))
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(c.re).FindStringSubmatch(string(b))
		if m == nil {
			t.Errorf("%s no longer contains the phrase %q that this test reads; update the test with the doc", c.file, c.phrase)
			continue
		}
		if got, want := storeDocInt(t, c.file, m[1]), c.want(); got != want {
			t.Errorf("%s says %d in %q; the code has %d. Update the number in %s", c.file, got, c.phrase, want, c.file)
		}
	}
}
