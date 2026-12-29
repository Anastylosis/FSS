package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/adrg/xdg"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// catCalls asks every question of both servers.
func catCalls() map[string][]map[string]any {
	out := map[string][]map[string]any{}
	for _, server := range catServers {
		out[catalogGapsTool] = append(out[catalogGapsTool], map[string]any{"in": server, "from_creator": []string{"Jane Roe"}})
		out[catalogDatesTool] = append(out[catalogDatesTool], map[string]any{"in": server, "one_day": true, "whole_library": true})
		out[findStoresTool] = append(out[findStoresTool], map[string]any{"in": server, "min_videos": 1})
	}
	return out
}

type catPage struct {
	pageJSON
	Entries, Videos, Performers []map[string]any
}

func (p catPage) list() []map[string]any { return slices.Concat(p.Entries, p.Videos, p.Performers) }

func TestMCPCatalogPagesHoldEveryEntryOnce(t *testing.T) {
	c := newCatFixture(t)
	f := &mcpFixture{cfg: c.cfg, session: connectMCP(t, c.cfg)}
	totals := map[string]int{catalogGapsTool: 9, catalogDatesTool: 3, findStoresTool: 2}
	for tool, calls := range catCalls() {
		for _, args := range calls {
			seen := map[string]bool{}
			for offset := 0; ; {
				a := maps.Clone(args)
				a["limit"], a["offset"] = 1, offset
				var p catPage
				f.callOK(t, tool, a, &p)
				if p.Total != totals[tool] || p.Count != len(p.list()) || p.Offset != offset || p.Limit != 1 {
					t.Fatalf("%s: %+v", tool, p.pageJSON)
				}
				for _, e := range p.list() {
					b, _ := json.Marshal(e)
					if seen[string(b)] {
						t.Errorf("%s: twice: %s", tool, b)
					}
					seen[string(b)] = true
				}
				if offset += p.Count; !p.HasMore {
					break
				}
			}
			if len(seen) != totals[tool] {
				t.Errorf("%s: %d entries over all pages", tool, len(seen))
			}
			for _, bad := range []map[string]any{{"limit": -1}, {"limit": pageMaxLimit + 1}, {"offset": -1}} {
				maps.Copy(bad, args)
				if je := errorCodeOf(t, f.call(t, tool, bad)); je.Code != codeInvalidArgs {
					t.Errorf("%s %v: %+v", tool, bad, je)
				}
			}
			var p catPage
			past := maps.Clone(args)
			past["offset"] = 1000
			f.callOK(t, tool, past, &p)
			if p.Count != 0 || p.HasMore || p.Total != totals[tool] || p.Limit != pageDefaultLimit {
				t.Errorf("%s past the end: %+v", tool, p.pageJSON)
			}
		}
	}
}

// The tool and the command have one result.
func TestMCPCatalogSameAsCommand(t *testing.T) {
	c := newCatFixture(t)
	f := &mcpFixture{cfg: c.cfg, session: connectMCP(t, c.cfg)}
	c.useConfig(t, catServers...)
	for tool, args := range map[string][]string{
		catalogGapsTool: {"gaps", "--from-creator", "Jane Roe"}, catalogDatesTool: {"dates", "--one-day"}, findStoresTool: {"stores", "--min-videos", "1"},
	} {
		in := maps.Clone(catCalls()[tool][0])
		delete(in, "whole_library")
		var got map[string]any
		f.callOK(t, tool, in, &got)
		out, err := runGolden(t, append([]string{"catalog"}, append(args, "--in", "stash", "--format", "json")...)...)
		if err != nil {
			t.Fatal(err)
		}
		var env struct{ Result map[string]any }
		if err := json.Unmarshal([]byte(out), &env); err != nil {
			t.Fatal(err)
		}
		a, _ := json.Marshal(got)
		b, _ := json.Marshal(env.Result)
		if string(a) != string(b) {
			t.Errorf("%s:\ntool    %s\ncommand %s", tool, a, b)
		}
	}
}

func TestMCPCatalogOnlyReads(t *testing.T) {
	c := newCatFixture(t)
	root := t.TempDir()
	db := filepath.Join(root, "sub", "none.db")
	c.cfg.DB = &db
	f := &mcpFixture{cfg: c.cfg, session: connectMCP(t, c.cfg)}
	roots := []string{c.dir, c.creators, root}
	before := snapshotContents(t, roots)
	var texts []string
	run := func(wantError bool) {
		for tool, calls := range catCalls() {
			for _, args := range calls {
				res := f.call(t, tool, args)
				if res.IsError != wantError {
					t.Errorf("%s %v: %s", tool, args, textOf(res))
				}
				b, _ := json.Marshal(res)
				texts = append(texts, string(b))
			}
		}
	}
	if out := captureStdout(t, func() { run(false) }); out != "" {
		t.Errorf("stdout got %q", out)
	}
	c.stash.mu.Lock()
	for _, q := range c.stash.queries {
		if strings.Contains(q, "mutation") {
			t.Errorf("Stash was written to: %s", q)
		}
	}
	c.stash.mu.Unlock()
	for _, r := range c.cove.requests() {
		if !strings.HasPrefix(r, "GET ") && !strings.HasSuffix(r, "/find") {
			t.Errorf("Cove was written to: %s", r)
		}
	}
	c.stash.Close()
	c.cove.srv.Close()
	run(true)
	if after := snapshotContents(t, roots); !maps.Equal(before, after) {
		t.Error("a file changed")
	}
	for _, s := range texts {
		if strings.Contains(s, "SECRET") || strings.Contains(s, coveTestToken) {
			t.Errorf("a credential is in %.300s", s)
		}
	}
}

func TestMCPCatalogProgress(t *testing.T) {
	c := newCatFixture(t)
	for i := range 250 {
		c.stash.lib.videos = append(c.stash.lib.videos, catVideo{id: 100 + i, title: fmt.Sprint("Filler ", i), file: "f.mp4", performers: []string{"Jane Roe"}})
	}
	var mu sync.Mutex
	var got []*mcp.ProgressNotificationParams
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(c.cfg).Connect(context.Background(), st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Params)
	}}).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	p := &mcp.CallToolParams{Name: findStoresTool, Arguments: map[string]any{"in": "stash"}}
	p.SetProgressToken("tok")
	if res, err := cs.CallTool(context.Background(), p); err != nil || res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	count := func() int { mu.Lock(); defer mu.Unlock(); return len(got) }
	for deadline := time.Now().Add(10 * time.Second); count() < 3 && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) < 3 {
		t.Fatalf("%d notifications", len(got))
	}
	for i, n := range got {
		if n.ProgressToken != "tok" || n.Total < n.Progress || i > 0 && n.Progress <= got[i-1].Progress {
			t.Errorf("notification %d: %+v", i, n)
		}
	}
	if !strings.Contains(got[0].Message, "performers") || !strings.Contains(got[len(got)-1].Message, "scenes") {
		t.Errorf("messages: %q ... %q", got[0].Message, got[len(got)-1].Message)
	}
}

// useConfig makes the fixture's configuration the one commands load.
func (f *catFixture) useConfig(t *testing.T, servers ...string) {
	t.Helper()
	b, err := os.ReadFile(f.file(t, servers...))
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "fss"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "fss", "config.yaml"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(xdg.Reload) // runs after the variables are restored
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("XDG_CONFIG_DIRS", t.TempDir())
	xdg.Reload()
	withCfg(t, cfg)
}

func TestGoldenCatalog(t *testing.T) {
	for _, server := range catServers {
		f := newCatFixture(t)
		f.useConfig(t, server)
		for _, tc := range []struct {
			name string
			args []string
		}{
			{"gaps", []string{"gaps", "--from-creator", "Jane Roe"}},
			{"gaps_page", []string{"gaps", "--from-studio", catClips, "--limit", "1", "--offset", "1"}},
			{"dates", []string{"dates", "--one-day"}},
			{"stores", []string{"stores", "--min-videos", "2"}},
			{"stores_none", []string{"stores"}},
		} {
			for _, format := range []string{"text", "json"} {
				if tc.name == "stores_none" && format == "json" {
					continue
				}
				out, err := runGolden(t, append(append([]string{"catalog"}, tc.args...), "--format", format)...)
				if err != nil {
					t.Fatal(err)
				}
				checkGolden(t, server+"_catalog_"+tc.name+"."+format+".golden", normalizeOut(out, f.dir))
			}
		}
	}
	newCatFixture(t).useConfig(t, catServers...)
	out, err := runGolden(t, "catalog", "gaps", "--from-creator", "Jane Roe", "--format", "json")
	if err == nil {
		t.Fatal("two servers configured, and none was chosen")
	}
	checkGolden(t, "catalog_error.json.golden", out)
}
