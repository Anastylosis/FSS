package cmd

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/scraper"
)

var docNumberWords = map[string]int{
	"one": 1, "two": 2, "three": 3, "four": 4, "five": 5, "six": 6, "seven": 7,
	"eight": 8, "nine": 9, "ten": 10,
}

func readDocFile(t *testing.T, file string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", file))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func docInt(t *testing.T, file, phrase, s string) int {
	t.Helper()
	if n, err := strconv.Atoi(s); err == nil {
		return n
	}
	n, ok := docNumberWords[strings.ToLower(s)]
	if !ok {
		t.Fatalf("%s: %q in %q is not a number this test reads", file, s, phrase)
	}
	return n
}

func days(d time.Duration) int { return int(d / (24 * time.Hour)) }

// TestDocsNumbersMatchCode pins the defaults, limits and thresholds that the
// user-facing docs quote. Each case reads the first group of a stable phrase.
func TestDocsNumbersMatchCode(t *testing.T) {
	topDefault := func(name string, f func() string) func() int {
		return func() int {
			n, err := strconv.Atoi(f())
			if err != nil {
				t.Fatalf("flag --%s has no integer default: %v", name, err)
			}
			return n
		}
	}
	fillPoints := fillDropPoints * 100
	cases := []struct {
		file, phrase string
		re           string
		want         func() int
	}{
		// The marketplace refresh shortcut.
		{"docs/usage.md", "older than the last scrape by more than **<N> days**", `by more than \*\*(\d+) days\*\*`, func() int { return int(shortcutMargin / (24 * time.Hour)) }},
		{"docs/usage.md", "that scrape is less than **<N> days** old", `less than \*\*(\d+) days\*\* old`, func() int { return int(shortcutCeiling / (24 * time.Hour)) }},
		{"docs/usage.md", "once its last scrape is <N> days old", `once its last scrape is (\d+) days old`, func() int { return int(shortcutCeiling / (24 * time.Hour)) }},
		{"docs/usage.md", "under <N> days", `past the window and under (\d+) days`, func() int { return int(shortcutCeiling / (24 * time.Hour)) }},
		{"docs/usage.md", "the <N> days count from", `the (\d+) days count from`, func() int { return int(shortcutCeiling / (24 * time.Hour)) }},
		{"docs/usage.md", "The <N> days cover", `The (\d+) days cover`, func() int { return int(shortcutMargin / (24 * time.Hour)) }},
		{"docs/usage.md", "fewer than **<N>%** of the listed creators", `fewer than \*\*(\d+)%\*\* of the listed`, func() int { return int(shortcutMinShare * 100) }},
		{"docs/usage.md", "more than **<N>%** of its entries", `more than \*\*(\d+)%\*\* of its entries`, func() int { return int(shortcutMaxUnattributed * 100) }},
		{"docs/usage.md", "more than **<N> days** old", `more than \*\*(\d+) days\*\* old`, func() int { return int(shortcutFreshWithin / (24 * time.Hour)) }},
		{"docs/usage.md", "dated within the last <N> days, more than", `dated within the last (\d+) days, more than`, func() int { return int(shortcutCeiling / (24 * time.Hour)) }},
		{"docs/usage.md", "more than **<N>%** name no creator", `more than \*\*(\d+)%\*\* name no creator`, func() int { return int(shortcutMaxRecentUnattributed * 100) }},
		{"docs/json-output.md", "dated within the last <N> days name no creator", `dated within the last (\d+) days name no creator`, func() int { return int(shortcutCeiling / (24 * time.Hour)) }},
		// Save guards.
		{"docs/usage.md", "re-sees **less than <N>%**", `re-sees \*\*less than (\d+)%\*\*`, func() int { return int(coverageCollapseRatio * 100) }},
		{"docs/usage.md", "| Fewer than <N> stored scenes |", `\| Fewer than (\d+) stored scenes \|`, func() int { return minStoredForCoverageCheck }},
		{"docs/usage.md", "would lose at least <N> still asks", `would lose at least (\w+) still asks`, func() int { return minLostForSmallCollapse }},
		{"docs/usage.md", "more than half** of at least **<N>**", `more than half\*\* of at least \*\*(\d+)\*\*`, func() int { return minReseenForChurnCheck }},
		{"docs/usage.md", "holds (at least <N>)", `holds \(at least\s+(\d+)\)`, func() int { return minStoredForCoverageCheck }},
		{"docs/json-output.md", "under half of at least <N> stored scenes", `under half of at least (\d+) stored scenes`, func() int { return minStoredForCoverageCheck }},
		{"docs/json-output.md", "also fewer than <N> when it would lose", `also fewer than (\d+) when it would lose`, func() int { return minStoredForCoverageCheck }},
		{"docs/json-output.md", "when it would lose at least <N> of them", `would lose at least (\w+) of them`, func() int { return minLostForSmallCollapse }},
		{"docs/json-output.md", "the studio holds (at least <N>)", `holds \(at least (\d+)\) and none`, func() int { return minStoredForCoverageCheck }},
		{"docs/json-output.md", "more than half of at least <N> re-collected", `more than half of at least (\d+) re-collected`, func() int { return minReseenForChurnCheck }},

		// Whole-marketplace scrapes.
		{"docs/usage.md", "is within the last <N> days is skipped", `is within the last (\d+) days is skipped`, func() int { return days(defaultMarketWindow) }},
		{"docs/json-output.md", "the refresh window (<N> days", `the refresh window \((\d+) days`, func() int { return days(defaultMarketWindow) }},
		{"docs/usage.md", "If <N> creators in a row end incomplete", `If (\d+) creators in a row end incomplete`, func() int { return blockBreakerAfter }},
		{"docs/json-output.md", "stops the run after <N> creators in a row", `stops the run after (\d+) creators in a row`, func() int { return blockBreakerAfter }},
		{"docs/usage.md", "(`repaired first:`, the first <N> by URL", "\\(`repaired first:`, the first (\\w+) by URL", func() int { return maxRepairsListed }},
		{"docs/usage.md", "(<N> ms for YourVids)", `\((\d+) ms for YourVids\)`, func() int {
			d, err := scraper.DirectoryForURL("https://yourvids.com")
			if err != nil {
				t.Fatal(err)
			}
			return int(d.SuggestedDelay().Milliseconds())
		}},

		// Marketplace and doctor lists, duplicates check, discover.
		{"docs/usage.md", "discover: changes the <N>-day window", `changes the (\d+)-day window`, func() int { return days(defaultMarketWindow) }},
		{"docs/usage.md", "--stale: refresh window (default <N> days)", `refresh window \(default (\d+) days\)`, func() int { return days(defaultMarketWindow) }},
		{"docs/usage.md", "marketplace --full: the <N>-day window still decides", `the (\d+)-day window still decides`, func() int { return days(defaultMarketWindow) }},
		{"docs/json-output.md", "discover: (`--stale`, default <N> days)", "`--stale`, default (\\d+) days\\)", func() int { return days(defaultMarketWindow) }},
		{"docs/json-output.md", "repairUrls names the first <N>", "`repairUrls` names the first (\\w+)\\.", func() int { return maxRepairsListed }},
		{"docs/json-output.md", "interrupted scrapes: the text names the first <N> studios", `names the first (\w+) studios, then`, func() int { return maxFlagsShown }},
		{"docs/usage.md", "interrupted scrapes: names the first <N> studios", `names the first (\w+) studios and counts`, func() int { return maxFlagsShown }},
		{"docs/usage.md", "studios stored twice: names the first <N> groups", `names the first (\w+) groups`, func() int { return maxFlagsShown }},
		{"docs/usage.md", "duplicates: shares at least <N>% of its own scenes", `shares at least (\d+)% of its own scenes`, func() int { f := duplicateOverlap; return int(f*100 + 0.5) }},
		{"docs/usage.md", "duplicates: each has at least <N>.", `each has at least (\d+)\.`, func() int { return minDuplicateScenes }},
		{"docs/usage.md", "duplicates: more than <N> keys at once", `more than (\w+) keys at once`, func() int { return maxSceneFanout }},

		// Detail retry window and trash sweep.
		{"docs/usage.md", "For **<N> days after the scene's `firstSeenAt`**", `For \*\*(\d+) days after the scene's`, func() int { return days(detailRetryWindow) }},
		{"docs/usage.md", "After <N> days the scene counts as known", `After (\d+) days the scene counts`, func() int { return days(detailRetryWindow) }},
		{"docs/metadata.md", "for <N> days after its `firstSeenAt`", `for (\d+) days after its`, func() int { return days(detailRetryWindow) }},
		{"docs/json-output.md", "(within <N> days of `firstSeenAt`)", `within (\d+) days of`, func() int { return days(detailRetryWindow) }},
		{"docs/usage.md", "sweeping trash older than <N> days", `sweeping trash older than (\d+) days`, func() int { return days(forgetTrashMaxAge) }},
		{"docs/json-output.md", "older than <N> days that this run deleted", `older than (\d+) days that this run`, func() int { return days(forgetTrashMaxAge) }},
		{"docs/storage.md", "swept after <N> days", `swept after (\d+) days`, func() int { return days(forgetTrashMaxAge) }},

		// Paging.
		{"docs/usage.md", "list-studios --limit default", "`--limit` \\| int \\| (\\d+) \\| Page size", func() int { return studiosDefaultLimit }},
		{"docs/usage.md", "list-studios Page size (max <N>)", `Page size \(max (\d+)\)`, func() int { return studiosMaxLimit }},
		{"docs/usage.md", "scenes --limit 0 means the default <N>", `means the default (\d+), otherwise`, func() int { return scenesDefaultLimit }},
		{"docs/usage.md", "scenes --limit otherwise 1 to <N>", `otherwise 1 to (\d+) \(`, func() int { return scenesMaxLimit }},

		// Flag and config defaults.
		{"docs/usage.md", "--delay default <N>", "`--delay` \\| int \\| `(\\d+)`", func() int { return config.Defaults().Delay }},
		{"docs/usage.md", "config sample delay: <N>", `(?m)^delay: (\d+) +# int`, func() int { return config.Defaults().Delay }},
		{"docs/usage.md", "--workers default <N>", "`--workers`, `-w` \\| int \\| (\\d+) \\|", func() int { return config.Defaults().Workers }},
		{"docs/usage.md", "config sample workers: <N>", `(?m)^workers: (\d+) +# int`, func() int { return config.Defaults().Workers }},
		{"docs/usage.md", "compare --top default <N>", "`--top` \\| int \\| (\\d+) \\| How many of the widest", topDefault("top", func() string { return compareCmd.Flags().Lookup("top").DefValue })},
		{"docs/usage.md", "check --scenes default <N>", "`--scenes`, `-n` \\| int \\| (\\d+) \\|", topDefault("scenes", func() string { return checkCmd.Flags().Lookup("scenes").DefValue })},
		{"docs/usage.md", "canary (default <N>), then stops", `\(default (\d+)\), then stops`, topDefault("scenes", func() string { return checkCmd.Flags().Lookup("scenes").DefValue })},
		{"docs/stash.md", "stash unmatched --top default <N>", "`--top` \\| int \\| `(\\d+)` \\| Limit number of results", topDefault("top", func() string { return stashUnmatchedCmd.Flags().Lookup("top").DefValue })},
		{"docs/stash.md", "stash import --top default <N>", "`--top` \\| int \\| `(\\d+)` \\| Limit number of Stash scenes", topDefault("top", func() string { return stashImportCmd.Flags().Lookup("top").DefValue })},
		{"docs/json-output.md", "a `delay` over <N> (one hour)", "delay` over (\\d+) \\(one hour\\)", func() int { return config.MaxDelayMS }},
		{"docs/usage.md", "the newest <N> releases", `the newest (\d+)\)`, func() int {
			m := regexp.MustCompile(`per_page=(\d+)`).FindStringSubmatch(releasesURL)
			if m == nil {
				t.Fatal("releasesURL has no per_page")
			}
			n, _ := strconv.Atoi(m[1])
			return n
		}},
		{"docs/stash.md", "batches of <N> scenes", `batches of (\d+) scenes`, func() int { return changelogFlushEvery }},

		// fss doctor run-history thresholds.
		{"docs/usage.md", "more than <N> points fewer", `more than (\d+) points fewer`, func() int { return int(fillPoints + 0.5) }},
		{"docs/usage.md", "at least <N> fresh scenes (up to five runs)", `at least (\d+) fresh scenes \(up to`, func() int { return minFillSample }},
		{"docs/usage.md", "fresh scenes (up to <N> runs)", `fresh scenes \(up to (\w+) runs\)`, func() int { return historyWindow }},
		{"docs/usage.md", "median of up to <N> such runs", `median of up to (\w+) such runs`, func() int { return historyWindow }},
		{"docs/usage.md", "that median is at least <N>", `that median is at least (\d+)`, func() int { return minStoredForCoverageCheck }},
		{"docs/usage.md", "Its last <N> runs all came back", `Its last (\w+) runs all came back`, func() int { return failingStreak }},

		// Exit codes.
		{"docs/usage.md", "| <N> | Success.", `\| (\d) \| Success\.`, func() int { return 0 }},
		{"docs/usage.md", "| <N> | Failure:", `\| (\d) \| Failure:`, func() int { return ExitFailure }},
		{"docs/usage.md", "| <N> | A save was refused", `\| (\d) \| A save was refused`, func() int { return ExitRefused }},
		{"docs/usage.md", "| <N> | Interrupted by SIGINT", `\| (\d) \| Interrupted by SIGINT`, func() int { return ExitInterrupted }},
		{"docs/json-output.md", "`<N>` success", "`(\\d)` success, `\\d` failure", func() int { return 0 }},
		{"docs/json-output.md", "`<N>` failure", "`(\\d)` failure, `\\d` a save", func() int { return ExitFailure }},
		{"docs/json-output.md", "`<N>` a save was refused or declined", "`(\\d)` a save was refused or\\s+declined", func() int { return ExitRefused }},
		{"docs/json-output.md", "`<N>` interrupted", "`(\\d)` interrupted\\.", func() int { return ExitInterrupted }},
	}
	for _, c := range cases {
		re := regexp.MustCompile(c.re)
		m := re.FindStringSubmatch(readDocFile(t, c.file))
		if m == nil {
			t.Errorf("%s no longer contains the phrase %q that this test reads; update the test with the doc", c.file, c.phrase)
			continue
		}
		if got, want := docInt(t, c.file, c.phrase, m[1]), c.want(); got != want {
			t.Errorf("%s says %d in %q; the code has %d. Update the number in %s", c.file, got, c.phrase, want, c.file)
		}
	}
}

// TestDocsHalfThresholds fails when a guard ratio stops being one half, which
// docs/usage.md and docs/json-output.md state in words ("under half").
func TestDocsHalfThresholds(t *testing.T) {
	if coverageCollapseRatio != 0.5 || fieldChurnRatio != 0.5 {
		t.Errorf("coverageCollapseRatio is %v and fieldChurnRatio %v; docs/usage.md and docs/json-output.md say \"half\" (under half, at least half, more than half). Update the docs",
			coverageCollapseRatio, fieldChurnRatio)
	}
	for _, f := range []string{"docs/usage.md", "docs/json-output.md"} {
		if !strings.Contains(readDocFile(t, f), "under half") {
			t.Errorf("%s no longer says \"under half\"; update this test with the doc", f)
		}
	}
}

// TestDocsProgressInterval fails when the progress cadence that docs quote as
// "about once a second" changes.
func TestDocsProgressInterval(t *testing.T) {
	for file, phrase := range map[string]string{
		"docs/usage.md":       "about once a second",
		"docs/json-output.md": "about one line a second",
	} {
		if !strings.Contains(readDocFile(t, file), phrase) {
			t.Errorf("%s no longer contains %q; update this test with the doc", file, phrase)
		}
	}
	if progressEvery != time.Second {
		t.Errorf("progressEvery is %v; docs/usage.md and docs/json-output.md say a second. Update both", progressEvery)
	}
}
