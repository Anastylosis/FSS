package torrentmeta

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// The docs say how many words a description without a heading needs.
func TestDocsMinWords(t *testing.T) {
	for file, re := range map[string]string{
		"identify.md": `passage of prose with at least (\d+) words`,
		"stash.md":    `fewer than (\d+) words that does not stand under a heading`,
	} {
		b, err := os.ReadFile("../../docs/" + file)
		if err != nil {
			t.Fatal(err)
		}
		m := regexp.MustCompile(re).FindSubmatch(b)
		if m == nil {
			t.Errorf("docs/%s no longer matches %q; update this test with the doc", file, re)
			continue
		}
		if n, _ := strconv.Atoi(string(m[1])); n != minWords {
			t.Errorf("docs/%s says %d words; the code has %d", file, n, minWords)
		}
	}
}
