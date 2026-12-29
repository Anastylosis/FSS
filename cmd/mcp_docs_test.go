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

// TestMCPToolsAreNamedEverywhere fails when a tool is missing from the help or
// from the list of valid names in the two sample configs.
func TestMCPToolsAreNamedEverywhere(t *testing.T) {
	texts := map[string]string{"fss mcp --help": mcpCmd.Long}
	for _, file := range []string{"../config.example.yaml", "config_default.yaml"} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		_, list, ok := strings.Cut(string(b), "# Valid names:")
		if !ok {
			t.Fatalf("%s no longer lists the valid names", file)
		}
		texts[file], _, _ = strings.Cut(list, "\nmcp:")
	}
	for where, text := range texts {
		for _, n := range mcpToolNames {
			if !regexp.MustCompile(`\b` + n + `\b`).MatchString(text) {
				t.Errorf("%s does not name %s", where, n)
			}
		}
	}
}

func TestMCPDocPageNumbers(t *testing.T) {
	b, err := os.ReadFile("../docs/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	for re, want := range map[string]int{
		`the page size, 1 to (\d+)\.`:    pageMaxLimit,
		`or with 0, it is (\d+)\.`:       pageDefaultLimit,
		`The other lists stop at (\d+) `: previewListMax,
		`and more than (\d+) means`:      pageMaxLimit,
	} {
		m := regexp.MustCompile(re).FindStringSubmatch(string(b))
		if m == nil {
			t.Fatalf("docs/mcp.md no longer matches %q", re)
		}
		if n, _ := strconv.Atoi(m[1]); n != want {
			t.Errorf("docs/mcp.md says %d for %q, the code %d", n, re, want)
		}
	}
	if studiosDefaultLimit != pageDefaultLimit || studiosMaxLimit != pageMaxLimit || scenesDefaultLimit != pageDefaultLimit || scenesMaxLimit != pageMaxLimit {
		t.Error("the tools no longer share one page size, which docs/mcp.md says they do")
	}
}
