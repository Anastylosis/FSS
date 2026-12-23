package cmd

import (
	"os"
	"regexp"
	"strconv"
	"strings"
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

// TestMCPDocListsEveryTool fails when a tool the server can register is
// missing from the tool table or the results table of docs/mcp.md.
func TestMCPDocListsEveryTool(t *testing.T) {
	b, err := os.ReadFile("../docs/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	doc := string(b)
	for _, n := range mcpToolNames {
		if got := strings.Count(doc, "| `"+n+"` |"); got != 2 {
			t.Errorf("docs/mcp.md has %d table rows for tool %s, want 2 (tools and results)", got, n)
		}
	}
}
