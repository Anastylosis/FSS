package all

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/scraper"
)

var numberWords = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7,
	"eight": 8, "nine": 9, "ten": 10,
}

func readDoc(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(repoRootDir(t), rel))
	if err != nil {
		t.Fatalf("reading %s: %v", rel, err)
	}
	return string(b)
}

// docNumber finds the first match of re in a doc and reads its first group as a
// number word.
func docNumber(t *testing.T, rel, phrase string, re *regexp.Regexp) int {
	t.Helper()
	m := re.FindStringSubmatch(readDoc(t, rel))
	if m == nil {
		t.Fatalf("%s no longer contains the phrase %q that this test reads; update the test with the doc", rel, phrase)
	}
	n, ok := numberWords[strings.ToLower(m[1])]
	if !ok {
		t.Fatalf("%s: %q is not a number word this test knows", rel, m[1])
	}
	return n
}

// TestDocsNumbersMatchCode pins counts that docs state in words and that the
// code can answer.
func TestDocsNumbersMatchCode(t *testing.T) {
	cases := []struct {
		file, phrase string
		re           *regexp.Regexp
		actual       func() int
	}{
		{
			"docs/architecture.md", "The `StudioScraper` interface has <N> methods",
			regexp.MustCompile("`StudioScraper` interface has (\\w+) methods"),
			func() int { return reflect.TypeOf((*scraper.StudioScraper)(nil)).Elem().NumMethod() },
		},
		{
			"CONTRIBUTING.md", "<N> scrapers implement it (scraper.MultiLingual)",
			regexp.MustCompile(`(\w+) scrapers implement it`),
			func() int {
				n := 0
				for _, s := range scraper.All() {
					if _, ok := s.(scraper.MultiLingual); ok {
						n++
					}
				}
				return n
			},
		},
	}
	for _, c := range cases {
		claimed := docNumber(t, c.file, c.phrase, c.re)
		if actual := c.actual(); claimed != actual {
			t.Errorf("%s says %d in %q; the code has %d. Update the number in %s", c.file, claimed, c.phrase, actual, c.file)
		}
	}
}

// TestPlatformDetectionHasNoSiteCounts keeps per-package site counts out of
// docs/platform-detection.md: they drifted whenever a site was added, and
// `fss list-scrapers` is the source for them.
func TestPlatformDetectionHasNoSiteCounts(t *testing.T) {
	re := regexp.MustCompile(`\(\d+ (?:sites?|studios|scrapers?)\b|\b\d+ sites\b`)
	for i, line := range strings.Split(readDoc(t, "docs/platform-detection.md"), "\n") {
		if m := re.FindString(line); m != "" {
			t.Errorf("docs/platform-detection.md:%d states a site count (%q); reword it without a number", i+1, m)
		}
	}
}
