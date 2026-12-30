package cmd

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

func listedTools(t *testing.T, c *config.Config) map[string]*mcp.Tool {
	t.Helper()
	res, err := connectMCP(t, c).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

// toolsWithoutAllow is mcpToolNames without the tools of a group in mcp.allow.
func toolsWithoutAllow() []string {
	return slices.DeleteFunc(slices.Clone(mcpToolNames), func(n string) bool {
		return changeToolGroups[n] != ""
	})
}

func allow(groups ...string) func(*config.Config) {
	return func(c *config.Config) { c.MCP.Allow = groups }
}

// What a client could try with the groups off fails as before they existed.
func TestMCPWithoutAllowNothingNewWorks(t *testing.T) {
	s := useMarketplace(t, "a")
	f := newJobsFixture(t)
	call := func(tool string, args map[string]any) (string, error) {
		res, err := f.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			return "", err
		}
		if !res.IsError {
			t.Errorf("%s %v worked: %s", tool, args, textOf(res))
		}
		return textOf(res), nil
	}
	if text, err := call("scrape", map[string]any{"urls": jobsURLs("x"), "mode": "incremental"}); err != nil || !strings.Contains(text, "additional properties") {
		t.Errorf("mode: %q, %v", text, err)
	}
	for _, tool := range []string{marketplacePreviewTool, marketplaceScrapeTool} {
		if text, err := call(tool, map[string]any{"url": s.root()}); err == nil {
			t.Errorf("%s: %s", tool, text)
		}
	}
	want := s.root() + " is a whole marketplace, not one studio; the scrape tool does not scrape every creator of a marketplace. Run `fss scrape " + s.root() + "` in a terminal, which shows the size of the run and asks first"
	if je := f.fails("scrape", map[string]any{"urls": []string{s.root()}}); je.Message != want || je.Reason != "marketplace_root" {
		t.Errorf("scrape: %+v", je)
	}
	if je := f.fails(testScraperTool, map[string]any{"url": s.root()}); je.Message != s.root()+" is a whole marketplace, not one studio: give the page of one creator on it" {
		t.Errorf("test_scraper: %+v", je)
	}
	f.awaitEnd(f.start("x").ID)
	var out jobStatusResult
	if raw := f.ok(jobStatusTool, nil, &out); strings.Contains(raw, "arketplace") {
		t.Errorf("job_status: %s", raw)
	}
	if s.total() != 0 {
		t.Errorf("requests: %v", s.hits)
	}
}

func TestMCPAllowGroupsChangeOnlyTheirTools(t *testing.T) {
	plain := listedTools(t, &config.Config{OutDir: t.TempDir()})
	with := func(change func(*config.MCPConfig)) map[string]*mcp.Tool {
		c := &config.Config{OutDir: t.TempDir()}
		change(&c.MCP)
		if err := checkMCPToolNames(c); err != nil {
			t.Error(err)
		}
		if err := checkMCPSettings(c); err != nil {
			t.Error(err)
		}
		return listedTools(t, c)
	}
	differ := func(got map[string]*mcp.Tool) []string {
		var names []string
		for n, tool := range got {
			if !reflect.DeepEqual(tool, plain[n]) {
				names = append(names, n)
			}
		}
		for n := range plain {
			if got[n] == nil {
				names = append(names, "-"+n)
			}
		}
		slices.Sort(names)
		return names
	}
	full, market := []string{config.MCPAllowFullScrape}, []string{config.MCPAllowMarketplace}
	for _, tc := range []struct {
		name            string
		allow, disabled []string
		want            []string
	}{
		{"full_scrape", full, nil, []string{jobStatusTool, "scrape", stopJobTool}},
		{"marketplace", market, nil, []string{jobStatusTool, marketplacePreviewTool, marketplaceScrapeTool, "scrape", stopJobTool}},
		{"names of tools that are off", nil, []string{marketplacePreviewTool, marketplaceScrapeTool}, nil},
		{"no preview, no scrape of it", market, []string{marketplacePreviewTool}, nil},
		{"only the preview", market, []string{marketplaceScrapeTool}, []string{jobStatusTool, marketplacePreviewTool, "scrape", stopJobTool}},
		{"no job_status, no marketplace scrape", market, []string{jobStatusTool}, []string{"-" + jobStatusTool, marketplacePreviewTool, "scrape", stopJobTool}},
		{"without scrape the jobs stay", market, []string{"scrape"}, []string{"-scrape", jobStatusTool, marketplacePreviewTool, marketplaceScrapeTool, stopJobTool}},
	} {
		got := with(func(m *config.MCPConfig) { m.Allow, m.DisabledTools = tc.allow, tc.disabled })
		if d := differ(got); !slices.Equal(d, tc.want) {
			t.Errorf("%s: %v differ, want %v", tc.name, d, tc.want)
		}
		if sc := got["scrape"]; sc != nil && *sc.Annotations.DestructiveHint != slices.Contains(tc.allow, config.MCPAllowFullScrape) {
			t.Errorf("%s: scrape destructive = %v", tc.name, *sc.Annotations.DestructiveHint)
		}
		for _, n := range []string{marketplacePreviewTool, marketplaceScrapeTool} {
			if tool := got[n]; tool != nil && (tool.Annotations.ReadOnlyHint || *tool.Annotations.DestructiveHint || !*tool.Annotations.OpenWorldHint) {
				t.Errorf("%s: %s annotations = %+v", tc.name, n, tool.Annotations)
			}
		}
	}
	d := with(func(m *config.MCPConfig) { m.Allow = market })[marketplacePreviewTool].Description
	for _, id := range supportedMarketplaces() {
		if !strings.Contains(d, id) {
			t.Errorf("the description does not name %s", id)
		}
	}
}
