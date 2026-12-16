package output

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
)

// TestDocsStateTheSlugCap fails when a doc quotes a slug cap that differs from
// maxSlugLen.
func TestDocsStateTheSlugCap(t *testing.T) {
	cases := []struct {
		file string
		re   *regexp.Regexp
	}{
		{"architecture.md", regexp.MustCompile(`slug is capped at (\d+) bytes`)},
		{"library.md", regexp.MustCompile(`capped at (\d+) bytes`)},
	}
	for _, c := range cases {
		b, err := os.ReadFile(filepath.Join("..", "docs", c.file))
		if err != nil {
			t.Fatal(err)
		}
		m := c.re.FindStringSubmatch(string(b))
		if m == nil {
			t.Fatalf("docs/%s no longer contains %q; update this test with the doc", c.file, c.re)
		}
		if n, _ := strconv.Atoi(m[1]); n != maxSlugLen {
			t.Errorf("docs/%s says the slug cap is %d bytes; maxSlugLen is %d. Update the number in that file", c.file, n, maxSlugLen)
		}
	}
}

// TestDocsStateTheSlugHashLength fails when docs/usage.md quotes a hash length
// that differs from the one Slugify appends.
func TestDocsStateTheSlugHashLength(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "docs", "usage.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`first (\w+) hex digits of the URL's SHA-256`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal(`docs/usage.md no longer contains "first <N> hex digits of the URL's SHA-256"; update this test with the doc`)
	}
	words := map[string]int{"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10}
	if n, ok := words[m[1]]; !ok || n != len(Slugify("")) {
		t.Errorf("docs/usage.md says %q hex digits; Slugify appends %d. Update the number in docs/usage.md", m[1], len(Slugify("")))
	}
}

// TestDocsStateTheAppendedCSVColumns fails when docs/metadata.md quotes a
// count of trailing CSV columns that differs from CSVHeaders.
func TestDocsStateTheAppendedCSVColumns(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "docs", "metadata.md"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile("`detailMissing` are the last (\\w+)\\s+columns").FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal("docs/metadata.md no longer contains \"`detailMissing` are the last <N> columns\"; update this test with the doc")
	}
	want := 0
	for i, h := range CSVHeaders {
		if h == "firstSeenAt" {
			want = len(CSVHeaders) - i
		}
	}
	words := map[string]int{"two": 2, "three": 3, "four": 4}
	if words[m[1]] != want || CSVHeaders[len(CSVHeaders)-1] != "detailMissing" {
		t.Errorf("docs/metadata.md says the last %s CSV columns are firstSeenAt, externalIds, detailMissing; CSVHeaders has %d from firstSeenAt on, ending in %q. Update the doc", m[1], want, CSVHeaders[len(CSVHeaders)-1])
	}
}
