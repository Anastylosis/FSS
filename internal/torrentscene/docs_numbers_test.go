package torrentscene

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// docs/stash.md says how far two lengths may differ.
func TestDocsTolerances(t *testing.T) {
	b, err := os.ReadFile("../../docs/stash.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`within (\d+) seconds, or within (\d+) seconds if the description gives only minutes`).FindSubmatch(b)
	if m == nil {
		t.Fatal("docs/stash.md no longer names the two tolerances; update this test with the doc")
	}
	for i, want := range []int{exactTolerance, minuteTolerance} {
		if n, _ := strconv.Atoi(string(m[i+1])); n != want {
			t.Errorf("docs/stash.md says %d seconds; the code has %d", n, want)
		}
	}
}
