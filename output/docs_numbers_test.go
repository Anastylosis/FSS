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
