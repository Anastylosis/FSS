package match

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestStashDocNumbers fails when docs/stash.md quotes a matching threshold that
// differs from the code.
func TestStashDocNumbers(t *testing.T) {
	b, err := os.ReadFile("../docs/stash.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	find := func(phrase, re string) int {
		m := regexp.MustCompile(re).FindStringSubmatch(doc)
		if m == nil {
			t.Fatalf("docs/stash.md no longer contains %q; update this test with the doc", phrase)
		}
		n, _ := strconv.Atoi(m[1])
		return n
	}
	if n := find("title covers >=<N>% of filename words", `title covers >=(\d+)% of filename words`); float64(n)/100 != titleWordMinRatio {
		t.Errorf("docs/stash.md says titles must cover %d%% of filename words; titleWordMinRatio is %v. Update the number in docs/stash.md", n, titleWordMinRatio)
	}
	if n := find("runs of <N>+ spaces", `runs of (\d+)\+ spaces`); n != mergeSpaceRun {
		t.Errorf("docs/stash.md says runs of %d+ spaces become newlines; mergeSpaceRun is %d. Update the number in docs/stash.md", n, mergeSpaceRun)
	}
	pct := durationTolerancePct * 100
	if n := find("max(<N>% of file duration, ...", `max\((\d+)% of file duration`); n != int(pct+0.5) {
		t.Errorf("docs/stash.md says a %d%% duration tolerance; durationTolerancePct is %v. Update the number in docs/stash.md", n, durationTolerancePct)
	}
	if n := find("..., <N> seconds)", `file duration, (\d+) seconds\)`); float64(n) != durationToleranceMin {
		t.Errorf("docs/stash.md says a %d second minimum duration tolerance; durationToleranceMin is %v. Update the number in docs/stash.md", n, durationToleranceMin)
	}
	if n := find("(more than <N>h)", `more than (\d+)h\)`); time.Duration(n)*time.Hour != sceneDateTolerance {
		t.Errorf("docs/stash.md says a %dh date tolerance; sceneDateTolerance is %v. Update the number in docs/stash.md", n, sceneDateTolerance)
	}
	for _, c := range []struct {
		tag string
		re  string
	}{
		{"4K Available", "`4K Available` if width >= (\\d+)"},
		{"Full HD Available", "`Full HD Available` if width >= (\\d+)"},
		{"HD Available", "`HD Available` if width >= (\\d+)"},
	} {
		w := find(c.tag+" if width >= <N>", c.re)
		if !slices.Equal(ResolutionTags(w), []string{c.tag}) || strings.Contains(strings.Join(ResolutionTags(w-1), ""), c.tag) {
			t.Errorf("docs/stash.md says %q starts at width %d; ResolutionTags disagrees. Update the number in docs/stash.md", c.tag, w)
		}
	}
}
