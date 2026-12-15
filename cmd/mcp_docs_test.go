package cmd

import (
	"os"
	"regexp"
	"strconv"
	"testing"
)

// TestMCPDocScrapeWorkerCap fails when docs/mcp.md quotes a worker cap that
// differs from maxScrapeWorkers.
func TestMCPDocScrapeWorkerCap(t *testing.T) {
	b, err := os.ReadFile("../docs/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`workers` + "`" + ` \(0 to (\d+);`).FindStringSubmatch(string(b))
	if m == nil {
		t.Fatal(`docs/mcp.md no longer contains "workers (0 to <N>;"; update this test with the doc`)
	}
	if n, _ := strconv.Atoi(m[1]); n != maxScrapeWorkers {
		t.Errorf("docs/mcp.md says the scrape worker cap is %d; maxScrapeWorkers is %d. Update the number in docs/mcp.md (twice)", n, maxScrapeWorkers)
	}
}
