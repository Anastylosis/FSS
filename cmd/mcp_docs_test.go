package cmd

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// TestMCPDocScrapeWorkerCap fails when docs/mcp.md quotes a worker cap that
// differs from maxScrapeWorkers, in either of the two places it does.
func TestMCPDocScrapeWorkerCap(t *testing.T) {
	b, err := os.ReadFile("../docs/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, re := range []string{
		"workers` \\(0 to (\\d+);",
		`higher values are\s+reduced to (\d+)\)`,
	} {
		m := regexp.MustCompile(re).FindStringSubmatch(string(b))
		if m == nil {
			t.Fatalf("docs/mcp.md no longer matches %q; update this test with the doc", re)
		}
		if n, _ := strconv.Atoi(m[1]); n != maxScrapeWorkers {
			t.Errorf("docs/mcp.md says the scrape worker cap is %d (%q); maxScrapeWorkers is %d. Update both numbers in docs/mcp.md", n, re, maxScrapeWorkers)
		}
	}
}
