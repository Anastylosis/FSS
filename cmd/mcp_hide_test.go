package cmd

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// everyToolConfig is a server with every tool, and each with every argument.
func everyToolConfig(t *testing.T) (*config.Config, string) {
	c := &config.Config{OutDir: t.TempDir()}
	c.MCP.Allow = config.MCPAllowGroups
	c.MCP.IdentifyDirs = map[string]string{"videos": t.TempDir()}
	c.MCP.TorrentDirs = map[string]string{"torrents": t.TempDir()}
	return c, "scenes.db"
}

func offeredTools(t *testing.T, cs *mcp.ClientSession) map[string]*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		out[tool.Name] = tool
	}
	return out
}

func readSchema(t *testing.T, from any) *jsonschema.Schema {
	t.Helper()
	b, err := json.Marshal(from)
	if err != nil {
		t.Fatal(err)
	}
	s := &jsonschema.Schema{}
	if err := json.Unmarshal(b, s); err != nil {
		t.Fatal(err)
	}
	return s
}

// schemaFields lists every field of a schema that holds no other.
func schemaFields(s *jsonschema.Schema, at string, out map[string]bool) {
	inside := false
	if s.Items != nil {
		schemaFields(s.Items, at+"[]", out)
		inside = true
	}
	for name, p := range s.Properties {
		schemaFields(p, strings.TrimPrefix(at+"."+name, "."), out)
		inside = true
	}
	if of := s.AdditionalProperties; of != nil && of.Not == nil {
		schemaFields(of, at+".*", out)
		inside = true
	}
	if !inside {
		out[at] = true
	}
}

// decidedFields lists every field that rules decide.
func decidedFields(n *hideNode, at string, limited bool, out map[string]bool) {
	for name, k := range n.kids {
		p := at + name
		if name != "[]" {
			p = strings.TrimPrefix(at+"."+name, ".")
		}
		decidedFields(k, p, limited, out)
	}
	if len(n.kids) == 0 && len(n.when) == 0 {
		out[at] = out[at] || !limited
	}
	for _, w := range n.when {
		decidedFields(w.node, at, true, out)
	}
}

// Whoever adds a tool, an argument or a field has to say in mcp_hide_rules.go
// whether it may leave a server with hidden names.
func TestMCPHideDecisions(t *testing.T) {
	c, sceneDB := everyToolConfig(t)
	tools := offeredTools(t, connectMCPDB(t, c, sceneDB))
	for _, name := range mcpToolNames {
		if tools[name] == nil {
			t.Errorf("the test server has no %s", name)
		}
		if _, ok := mcpHide[name]; !ok {
			t.Errorf("%s: no decision", name)
		}
	}
	for name := range mcpHide {
		tool := tools[name]
		if tool == nil {
			t.Errorf("%s: a decision about no tool", name)
			continue
		}
		rules := hideRulesOf(name)
		args := slices.Sorted(maps.Keys(readSchema(t, tool.InputSchema).Properties))
		if decided := slices.Sorted(slices.Values(rules.argNames())); !slices.Equal(args, decided) {
			t.Errorf("%s: arguments\n has     %v\n decided %v", name, args, decided)
		}
		has, decided := map[string]bool{}, map[string]bool{}
		schemaFields(readSchema(t, tool.OutputSchema), "", has)
		decidedFields(rules.result, "", false, decided)
		for f := range has {
			if !decided[f] {
				t.Errorf("%s: no decision about %s", name, f)
			}
		}
		for f := range decided {
			if !has[f] {
				t.Errorf("%s: a decision about %s, which it does not have", name, f)
			}
		}
	}
}
