package cmd

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
)

func toolsJSON(t *testing.T, c *config.Config, sceneDB string) string {
	t.Helper()
	res, err := connectMCPDB(t, c, sceneDB).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.MarshalIndent(res.Tools, "", " ")
	if err != nil {
		t.Fatal(err)
	}
	return string(b) + "\n"
}

// Without mcp.allow a client sees exactly what it saw before there was one.
// Do not update the golden files to make a new group's tools or fields fit.
func TestMCPToolsWithoutAGroupStayAsTheyWere(t *testing.T) {
	c := config.Defaults()
	c.OutDir = t.TempDir()
	checkGolden(t, "mcp_tools.golden.json", toolsJSON(t, c, ""))
	c.MCP.IdentifyDirs = map[string]string{"movies": t.TempDir()}
	c.MCP.TorrentDirs = map[string]string{"films": t.TempDir()}
	checkGolden(t, "mcp_tools_dirs.golden.json", toolsJSON(t, c, ""))
}
