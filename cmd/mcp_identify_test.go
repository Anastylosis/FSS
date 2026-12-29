package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// identifyLibraryFixture is a video directory with one matching file at the
// top and one in a subdirectory, plus a server configured to scan it.
type identifyLibraryFixture struct {
	*mcpFixture
	videos string
}

func newIdentifyFixture(t *testing.T, extra map[string]string) *identifyLibraryFixture {
	t.Helper()
	out := t.TempDir()
	writeScenesFile(t, out, "a.json", mcpStore, mcpScenes(mcpStore))
	videos := t.TempDir()
	for _, rel := range []string{"Alpha Scene.mp4", filepath.Join("sub", "Beta Scene.mkv"), "Unknown Thing.mp4"} {
		p := filepath.Join(videos, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	dirs := map[string]string{"movies": videos}
	for k, v := range extra {
		dirs[k] = v
	}
	c := &config.Config{OutDir: out, MCP: config.MCPConfig{IdentifyDirs: dirs}}
	return &identifyLibraryFixture{&mcpFixture{cfg: c, dir: out, session: connectMCP(t, c)}, videos}
}

func toolNames(t *testing.T, s *mcp.ClientSession) []string {
	t.Helper()
	res, err := s.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
	}
	return names
}

func errorCodeOf(t *testing.T, res *mcp.CallToolResult) jsonError {
	t.Helper()
	if !res.IsError {
		t.Fatalf("want isError, got %s", textOf(res))
	}
	var je jsonError
	if err := json.Unmarshal([]byte(textOf(res)), &je); err != nil {
		t.Fatalf("error text %q: %v", textOf(res), err)
	}
	return je
}

func TestMCPIdentifyPreviewRegisteredOnlyWhenConfigured(t *testing.T) {
	f := newIdentifyFixture(t, nil)
	if !slices.Contains(toolNames(t, f.session), identifyPreviewTool) {
		t.Error("identify_preview missing with a library configured")
	}
	if slices.Contains(toolNames(t, connectMCP(t, &config.Config{OutDir: t.TempDir()})), identifyPreviewTool) {
		t.Error("identify_preview registered without a library")
	}
	c := &config.Config{OutDir: t.TempDir(), MCP: config.MCPConfig{
		IdentifyDirs:  map[string]string{"movies": t.TempDir()},
		DisabledTools: []string{identifyPreviewTool},
	}}
	if slices.Contains(toolNames(t, connectMCP(t, c)), identifyPreviewTool) {
		t.Error("identify_preview registered although disabled_tools names it")
	}
	if err := checkMCPToolNames(c); err != nil {
		t.Errorf("identify_preview rejected in disabled_tools: %v", err)
	}
	all := &config.Config{OutDir: t.TempDir(), MCP: config.MCPConfig{IdentifyDirs: map[string]string{"movies": t.TempDir()}}}
	allowAll(all)
	got := toolNames(t, connectMCP(t, all))
	want := slices.Clone(mcpToolNames)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("registered %v, mcpToolNames %v", got, want)
	}
}

func TestMCPIdentifyPreviewSingleLibraryNeedsNoName(t *testing.T) {
	f := newIdentifyFixture(t, nil)
	var out identifyPreviewResult
	f.callOK(t, identifyPreviewTool, map[string]any{}, &out)
	if out.Library != "movies" || out.Apply || out.Found != 3 || out.Stats.Matched != 2 || out.Stats.Unmatched != 1 {
		t.Errorf("result = %+v", out)
	}
	var titles []string
	for _, file := range out.Files {
		if file.Status == "matched" {
			titles = append(titles, file.File+"="+file.Title)
			if file.NFOWritten {
				t.Errorf("%s reports an .nfo written", file.File)
			}
		}
	}
	slices.Sort(titles)
	if want := []string{"Alpha Scene.mp4=Alpha Scene", "sub/Beta Scene.mkv=Beta Scene"}; !slices.Equal(titles, want) {
		t.Errorf("matched = %v, want %v", titles, want)
	}
}

func TestMCPIdentifyPreviewLibraryErrors(t *testing.T) {
	f := newIdentifyFixture(t, map[string]string{"clips": t.TempDir()})
	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"two libraries, none named", map[string]any{}},
		{"unknown library", map[string]any{"library": "nope"}},
	} {
		je := errorCodeOf(t, f.call(t, identifyPreviewTool, tc.args))
		if je.Code != codeInvalidArgs || !strings.Contains(je.Message, "clips, movies") {
			t.Errorf("%s: %+v, want invalid_args listing both names", tc.name, je)
		}
	}
	var out identifyPreviewResult
	f.callOK(t, identifyPreviewTool, map[string]any{"library": "movies"}, &out)
	if out.Library != "movies" || out.Found != 3 {
		t.Errorf("named library: %+v", out)
	}
}

func TestMCPIdentifyPreviewMissingDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "unmounted")
	f := newIdentifyFixture(t, map[string]string{"nas": missing})
	je := errorCodeOf(t, f.call(t, identifyPreviewTool, map[string]any{"library": "nas"}))
	if je.Code != codeInvalidArgs || !strings.Contains(je.Message, `"nas"`) || !strings.Contains(je.Message, missing) {
		t.Errorf("error = %+v, want invalid_args naming the library and path", je)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the missing directory was created: %v", err)
	}
}

func TestMCPIdentifyDirsValidatedAtStart(t *testing.T) {
	abs := t.TempDir()
	for _, tc := range []struct {
		name string
		dirs map[string]string
		key  string
		bad  bool
	}{
		{"ok", map[string]string{"movies": abs, "clips_2-b": abs}, "", false},
		{"relative path", map[string]string{"movies": "videos"}, "mcp.identify_dirs.movies", true},
		{"empty path", map[string]string{"movies": ""}, "mcp.identify_dirs.movies", true},
		{"upper case name", map[string]string{"Movies": abs}, "mcp.identify_dirs", true},
		{"leading dash", map[string]string{"-x": abs}, "mcp.identify_dirs", true},
		{"slash in name", map[string]string{"a/b": abs}, "mcp.identify_dirs", true},
		{"name too long", map[string]string{strings.Repeat("a", 33): abs}, "mcp.identify_dirs", true},
	} {
		err := checkMCPSettings(&config.Config{MCP: config.MCPConfig{IdentifyDirs: tc.dirs}})
		if !tc.bad {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if err == nil || !strings.Contains(err.Error(), tc.key) || toJSONError(err).Code != codeConfig {
			t.Errorf("%s: err = %v, want a config error naming %s", tc.name, err, tc.key)
		}
	}
}

func TestMCPIdentifyPreviewWritesNothing(t *testing.T) {
	f := newIdentifyFixture(t, nil)
	before := snapshotTree(t, f.videos)
	var out identifyPreviewResult
	f.callOK(t, identifyPreviewTool, map[string]any{}, &out)
	if out.Stats.Matched == 0 {
		t.Fatalf("nothing matched, the test proves nothing: %+v", out)
	}
	if after := snapshotTree(t, f.videos); !slices.Equal(before, after) {
		t.Errorf("directory changed:\nbefore %v\nafter  %v", before, after)
	}
	if out.ReportPath != "" || out.Posters != nil {
		t.Errorf("report or posters in a dry run: %+v", out)
	}
}

func TestMCPIdentifyPreviewTopCapsFiles(t *testing.T) {
	f := newIdentifyFixture(t, nil)
	var out identifyPreviewResult
	f.callOK(t, identifyPreviewTool, map[string]any{"top": 1}, &out)
	if len(out.Files) != 1 || out.Omitted != 2 || out.Found != 3 || out.Stats.Total != 3 {
		t.Errorf("files=%d omitted=%d stats=%+v", len(out.Files), out.Omitted, out.Stats)
	}
	out = identifyPreviewResult{}
	f.callOK(t, identifyPreviewTool, map[string]any{"top": 100000}, &out)
	if len(out.Files) != 3 || out.Omitted != 0 {
		t.Errorf("uncapped: files=%d omitted=%d", len(out.Files), out.Omitted)
	}
}

func TestMCPIdentifyPreviewSourceFilter(t *testing.T) {
	f := newIdentifyFixture(t, nil)
	var out identifyPreviewResult
	f.callOK(t, identifyPreviewTool, map[string]any{"from_studio": []string{mcpStore}}, &out)
	if out.Stats.Matched != 2 {
		t.Errorf("filter on the stored studio: %+v", out.Stats)
	}
	if res := f.call(t, identifyPreviewTool, map[string]any{"from_studio": []string{"https://nobody.example.com"}}); !res.IsError {
		t.Errorf("a filter matching no scene must fail, got %s", textOf(res))
	}
}

func TestMCPIdentifyPreviewTakesNoPathInput(t *testing.T) {
	f := newIdentifyFixture(t, nil)
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != identifyPreviewTool {
			continue
		}
		b, _ := json.Marshal(tool.InputSchema)
		var sch struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(b, &sch); err != nil {
			t.Fatal(err)
		}
		for _, k := range []string{"library", "top", "from_studio"} {
			if _, ok := sch.Properties[k]; !ok {
				t.Errorf("input lacks %q: %v", k, sch.Properties)
			}
		}
		for _, k := range []string{"dir", "path", "directory", "db", "apply", "force", "poster"} {
			if _, ok := sch.Properties[k]; ok {
				t.Errorf("input exposes %q", k)
			}
		}
		a := tool.Annotations
		if a == nil || !a.ReadOnlyHint || a.OpenWorldHint == nil || *a.OpenWorldHint {
			t.Errorf("annotations = %+v, want read-only and closed-world", a)
		}
		return
	}
	t.Fatal("identify_preview not listed")
}
