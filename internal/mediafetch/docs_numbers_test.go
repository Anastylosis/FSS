package mediafetch

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// TestSecurityDocNumbers fails when SECURITY.md quotes a size cap or redirect
// limit that differs from the code.
func TestSecurityDocNumbers(t *testing.T) {
	b, err := os.ReadFile("../../SECURITY.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	cases := []struct {
		phrase string
		re     *regexp.Regexp
		want   int
	}{
		{"response bodies are capped at <N> MiB", regexp.MustCompile(`capped at (\d+) MiB`), MaxBytes >> 20},
		{"every redirect (at most <N>)", regexp.MustCompile(`redirect \(at most (\d+)\)`), maxRedirects},
	}
	for _, c := range cases {
		m := c.re.FindStringSubmatch(doc)
		if m == nil {
			t.Fatalf("SECURITY.md no longer contains %q; update this test with the doc", c.phrase)
		}
		if n, _ := strconv.Atoi(m[1]); n != c.want {
			t.Errorf("SECURITY.md says %d in %q; the code has %d. Update the number in SECURITY.md", n, c.phrase, c.want)
		}
	}
}

// TestStashDocCoverCap fails when docs/stash.md quotes a cover size cap that
// differs from MaxBytes.
func TestStashDocCoverCap(t *testing.T) {
	b, err := os.ReadFile("../../docs/stash.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`capped at (\d+) MiB`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal(`docs/stash.md no longer contains "capped at <N> MiB"; update this test with the doc`)
	}
	if n, _ := strconv.Atoi(m[1]); n != MaxBytes>>20 {
		t.Errorf("docs/stash.md says the cover cap is %d MiB; MaxBytes is %d MiB. Update the number in docs/stash.md", n, MaxBytes>>20)
	}
}
