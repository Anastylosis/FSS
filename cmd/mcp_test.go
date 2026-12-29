package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

const mcpStore = "https://main.example.com"

type mcpFixture struct {
	cfg     *config.Config
	dir     string
	db      string
	session *mcp.ClientSession
}

func mcpScenes(url string) []models.Scene {
	now := time.Now().UTC()
	return []models.Scene{
		{ID: "1", SiteID: "example", StudioURL: url, Title: "Alpha Scene", URL: url + "/1", Performers: []string{"Jane"}, Tags: []string{"red"}, Date: now.AddDate(0, 0, -2), ScrapedAt: now, FirstSeenAt: now},
		{ID: "2", SiteID: "example", StudioURL: url, Title: "Beta Scene", URL: url + "/2", Performers: []string{"Jo"}, Tags: []string{"blue"}, Date: now.AddDate(0, 0, -1), ScrapedAt: now, FirstSeenAt: now},
	}
}

func connectMCP(t *testing.T, c *config.Config) *mcp.ClientSession {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(c).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func newMCPFixture(t *testing.T) *mcpFixture {
	t.Helper()
	const storeURL = mcpStore
	dir := t.TempDir()
	writeScenesFile(t, dir, "a.json", storeURL, mcpScenes(storeURL))
	writeScenesFile(t, dir, "b.json", storeB, []models.Scene{priced(storeB, "Alpha Scene", 10)})
	writeScenesFile(t, dir, "c.json", storeA, []models.Scene{priced(storeA, "Alpha Scene", 30), priced(storeA, "A Exclusive", 5)})

	cdir := t.TempDir()
	yaml := "name: Someone\nstores:\n  - url: " + storeA + "\n  - url: " + storeB + "\n"
	if err := os.WriteFile(filepath.Join(cdir, "someone.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}

	db := filepath.Join(t.TempDir(), "s.db")
	sq, err := store.NewSQLite(db)
	if err != nil {
		t.Fatal(err)
	}
	if err := sq.UpsertStudio(store.KeyFor(storeURL), models.Studio{URL: storeURL, SiteID: "example", AddedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := sq.Save(store.KeyFor(storeURL), mcpScenes(storeURL)); err != nil {
		t.Fatal(err)
	}
	_ = sq.Close()

	c := &config.Config{OutDir: dir, CreatorsDir: cdir}
	return &mcpFixture{cfg: c, dir: dir, db: db, session: connectMCP(t, c)}
}

func (f *mcpFixture) call(t *testing.T, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := f.session.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	return res
}

func (f *mcpFixture) callOK(t *testing.T, name string, args map[string]any, out any) {
	t.Helper()
	res := f.call(t, name, args)
	if res.IsError {
		t.Fatalf("%s: isError: %s", name, textOf(res))
	}
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, out); err != nil {
		t.Fatalf("%s: decoding %s: %v", name, b, err)
	}
}

func textOf(res *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestMCPListsTools(t *testing.T) {
	f := newMCPFixture(t)
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	openWorld := map[string]bool{
		"check_url": false, "list_scrapers": false, "list_studios": false,
		"find_scenes": false, "compare_creator": false, "doctor": true, "version": true, "stash_import_preview": true,
		"cove_import_preview": true, "list_creators": false, "stash_unmatched": true, "cove_unmatched": true, jobStatusTool: false,
		catalogGapsTool: true, catalogDatesTool: true, findStoresTool: true,
	}
	got := map[string]*mcp.Tool{}
	for _, tool := range res.Tools {
		got[tool.Name] = tool
	}
	for name, open := range openWorld {
		tool := got[name]
		if tool == nil {
			t.Errorf("missing tool %s", name)
			continue
		}
		a := tool.Annotations
		if a == nil || !a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint ||
			a.OpenWorldHint == nil || *a.OpenWorldHint != open {
			t.Errorf("%s annotations = %+v, want read-only, non-destructive, openWorld=%v", name, a, open)
		}
		if tool.Description == "" || tool.InputSchema == nil || tool.OutputSchema == nil {
			t.Errorf("%s lacks description or schemas", name)
		}
	}
	// These fetch from a URL the client chose, so they must not claim to be
	// read-only: clients that gate non-read-only tools then ask first.
	for _, name := range []string{"detect_platform", testScraperTool} {
		tool := got[name]
		if tool == nil || tool.Annotations == nil || tool.Annotations.ReadOnlyHint ||
			tool.Annotations.OpenWorldHint == nil || !*tool.Annotations.OpenWorldHint ||
			tool.Annotations.DestructiveHint == nil || *tool.Annotations.DestructiveHint {
			t.Errorf("%s annotations = %+v, want not read-only, non-destructive, open-world", name, tool)
		}
	}
	for name := range got {
		if _, ok := openWorld[name]; !ok && name != "scrape" && name != stopJobTool && name != "detect_platform" && name != testScraperTool && name != identifyPreviewTool {
			t.Errorf("unexpected tool %s", name)
		}
	}
}

func TestMCPDisabledToolsAreNotRegistered(t *testing.T) {
	c := &config.Config{OutDir: t.TempDir(), MCP: config.MCPConfig{DisabledTools: []string{"scrape", "detect_platform"}}}
	res, err := connectMCP(t, c).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range res.Tools {
		names[tool.Name] = true
	}
	// identify_preview is conditional and not configured here; the job tools
	// go with scrape.
	if names["scrape"] || names[jobStatusTool] || names[stopJobTool] || names["detect_platform"] || !names["check_url"] || len(names) != len(mcpToolNames)-len(changeToolGroups)-5 {
		t.Errorf("tools = %v", names)
	}
	if err := checkMCPToolNames(c); err != nil {
		t.Errorf("valid names rejected: %v", err)
	}
	c.MCP.DisabledTools = []string{"scrap"}
	if err := checkMCPToolNames(c); err == nil {
		t.Error("a misspelt tool name must be rejected")
	}
}

func TestMCPToolNamesMatchRegisteredTools(t *testing.T) {
	res, err := connectMCP(t, &config.Config{OutDir: t.TempDir()}).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, tool := range res.Tools {
		got = append(got, tool.Name)
	}
	want := slices.DeleteFunc(slices.Clone(mcpToolNames), func(n string) bool { return n == identifyPreviewTool || changeToolGroups[n] != "" })
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("mcpToolNames = %v, registered %v", want, got)
	}
}

func TestMCPCheckAndListScrapers(t *testing.T) {
	f := newMCPFixture(t)
	var chk checkResult
	f.callOK(t, "check_url", map[string]any{"url": "no-such-site.invalid"}, &chk)
	if chk.Supported || chk.URL != "https://no-such-site.invalid" || chk.RequestSupportURL == "" {
		t.Errorf("check = %+v", chk)
	}

	s := firstScraper(t)
	var ls listScrapersResult
	f.callOK(t, "list_scrapers", map[string]any{"match": s.ID()}, &ls)
	if ls.Count == 0 || !slices.ContainsFunc(ls.Scrapers, func(x scraperInfo) bool { return x.ID == s.ID() }) {
		t.Errorf("list_scrapers missed %s: %+v", s.ID(), ls)
	}
}

func TestMCPDetectPlatform(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "<html>nothing to see</html>")
	}))
	t.Cleanup(srv.Close)
	f := newMCPFixture(t)
	var res detectResult
	f.callOK(t, "detect_platform", map[string]any{"url": srv.URL}, &res)
	if res.Supported || res.Platforms == nil {
		t.Errorf("detect = %+v", res)
	}
}

func TestMCPListStudiosAndFindScenes(t *testing.T) {
	f := newMCPFixture(t)
	f.cfg.DB = &f.db
	var studios listStudiosResult
	f.callOK(t, "list_studios", nil, &studios)
	if studios.Count != 1 || studios.Studios[0].URL != mcpStore {
		t.Errorf("studios = %+v", studios)
	}

	var sc scenesResult
	f.callOK(t, "find_scenes", map[string]any{"title": "alpha", "from_studio": []string{mcpStore}}, &sc)
	// A configured db: says where scrape writes, not where reads come from.
	if sc.Source.Kind != "json" || sc.Total != 1 || sc.Scenes[0].Title != "Alpha Scene" {
		t.Fatalf("scenes = %+v", sc)
	}
	if len(sc.Scenes[0].Tags) != 0 || sc.Scenes[0].Description != "" {
		t.Errorf("brief should be the default, got %+v", sc.Scenes[0])
	}

	f.callOK(t, "find_scenes", map[string]any{"brief": false, "tags": []string{"RED"}}, &sc)
	if sc.Source.Kind != "json" || sc.Total != 1 || len(sc.Scenes[0].Tags) != 1 {
		t.Errorf("full scenes = %+v", sc)
	}

	f.cfg.DB = nil
	f.callOK(t, "find_scenes", map[string]any{"from_studio": []string{mcpStore}, "limit": 1, "sort": "title", "asc": true}, &sc)
	if sc.Source.Kind != "json" || sc.Count != 1 || !sc.HasMore || sc.Scenes[0].Title != "Alpha Scene" {
		t.Errorf("paging = %+v", sc)
	}
}

func TestMCPCompareCreator(t *testing.T) {
	f := newMCPFixture(t)
	var res compareResultJSON
	f.callOK(t, "compare_creator", map[string]any{"from_creator": []string{"Someone"}, "top": 5, "exclusives": true}, &res)
	if len(res.Creators) != 1 || res.Creators[0].Name != "Someone" || res.CSVPath != "" {
		t.Errorf("compare = %+v", res)
	}

	var def compareResultJSON
	f.callOK(t, "compare_creator", map[string]any{"from_creator": []string{"Someone"}}, &def)
	if len(def.Creators) != 1 || len(def.Creators[0].WidestGaps) == 0 {
		t.Errorf("omitted top should default to 10: %+v", def)
	}
}

func TestMCPDoctorAndVersion(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	prevEgress := egressURL
	t.Cleanup(func() { egressURL = prevEgress })
	egressURL = "http://127.0.0.1:1/zen" // keeps the egress check off the network
	prev, pb := fetchLatestRelease, buildVersion
	t.Cleanup(func() { fetchLatestRelease, buildVersion = prev, pb })
	buildVersion = "v1.0.0"
	fetchLatestRelease = func(context.Context) (latestRelease, error) { return latestRelease{TagName: "v1.2.0"}, nil }

	f := newMCPFixture(t)
	var v versionResult
	f.callOK(t, "version", nil, &v)
	if v.Version != "v1.0.0" || v.Latest == nil || *v.Latest != "v1.2.0" || !v.UpdateAvailable {
		t.Errorf("version = %+v", v)
	}

	var d doctorResult
	f.callOK(t, "doctor", nil, &d)
	if len(d.Checks) == 0 {
		t.Errorf("doctor = %+v", d)
	}
	for _, c := range d.Checks {
		if c.Status == "" || c.OK != (c.Status != statusFail) {
			t.Errorf("check %q: ok=%v status=%q", c.Name, c.OK, c.Status)
		}
	}
}

func TestMCPStashImportPreview(t *testing.T) {
	f := newMCPFixture(t)
	srv := stashJSONServer(t, `[{"id":"7","title":"","files":[{"path":"/v/Alpha Scene.mp4","basename":"Alpha Scene.mp4"}]}]`)
	f.cfg.Stash = config.StashConfig{URL: srv.URL, Tag: "fss-imported"}

	var res importResultJSON
	f.callOK(t, "stash_import_preview", map[string]any{"from_studio": []string{mcpStore}}, &res)
	if res.Apply || res.Stats.Total != 1 || len(res.Scenes) != 1 || res.Scenes[0].Status != "wouldUpdate" {
		t.Errorf("preview = %+v", res)
	}
}

func TestMCPCoveImportPreview(t *testing.T) {
	f := newMCPFixture(t)
	cv := newFakeCove(t)
	cv.token = coveTestToken
	cv.addVideo(7, "Alpha Scene.mp4", nil)
	f.cfg.Cove = config.CoveConfig{URL: cv.srv.URL, APIToken: coveTestToken, Tag: "fss-imported"}

	var res coveImportResultJSON
	f.callOK(t, "cove_import_preview", map[string]any{"from_studio": []string{mcpStore}}, &res)
	if res.Apply || res.Stats.Total != 1 || len(res.Scenes) != 1 || res.Scenes[0].Status != "wouldUpdate" {
		t.Errorf("preview = %+v", res)
	}
}

func TestMCPNoClientChosenPathsOrStash(t *testing.T) {
	f := newMCPFixture(t)
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	banned := []string{"dir", "creators_dir", "db", "api_key", "api_token", "stash_url", "stash_api_key", "cove_url", "cove_api_token"}
	checked := 0
	for _, tool := range res.Tools {
		b, _ := json.Marshal(tool.InputSchema)
		var sch struct {
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(b, &sch); err != nil {
			t.Fatal(err)
		}
		for _, k := range banned {
			if _, ok := sch.Properties[k]; ok {
				t.Errorf("%s exposes input %q", tool.Name, k)
			}
		}
		switch tool.Name {
		case "list_studios", "list_creators", "find_scenes", "compare_creator", "stash_import_preview", "cove_import_preview",
			"stash_unmatched", "cove_unmatched", catalogGapsTool, catalogDatesTool, findStoresTool:
			checked++
		}
	}
	if checked != 11 {
		t.Errorf("checked %d tools", checked)
	}
}

func TestMCPStashPreviewUsesConfiguredStash(t *testing.T) {
	f := newMCPFixture(t)
	var hits atomic.Int32
	evil := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	t.Cleanup(evil.Close)
	good := stashJSONServer(t, `[{"id":"7","title":"","files":[{"path":"/v/Alpha Scene.mp4","basename":"Alpha Scene.mp4"}]}]`)
	f.cfg.Stash = config.StashConfig{URL: good.URL}

	res := f.call(t, "stash_import_preview", map[string]any{"stash_url": evil.URL, "stash_api_key": "k"})
	if !res.IsError || !strings.Contains(textOf(res), "additional properties") {
		t.Errorf("client stash inputs must be rejected: %s", textOf(res))
	}
	var out importResultJSON
	f.callOK(t, "stash_import_preview", map[string]any{"from_studio": []string{mcpStore}}, &out)
	if out.Stats.Total != 1 || hits.Load() != 0 {
		t.Errorf("stats=%+v evil hits=%d", out.Stats, hits.Load())
	}
}

func snapshotTree(t *testing.T, root string) []string {
	t.Helper()
	var all []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil {
			all = append(all, p)
		}
		return nil
	})
	return all
}

func TestMCPReadToolsDoNotCreateMissingDB(t *testing.T) {
	f := newMCPFixture(t)
	root := t.TempDir()
	missing := filepath.Join(root, "sub", "none.db")
	f.cfg.DB = &missing
	srv := stashJSONServer(t, `[]`)
	f.cfg.Stash = config.StashConfig{URL: srv.URL}
	cv := newFakeCove(t)
	f.cfg.Cove = config.CoveConfig{URL: cv.srv.URL}
	before := snapshotTree(t, root)
	res := f.call(t, "list_studios", nil)
	var jerr struct{ Message string }
	_ = json.Unmarshal([]byte(textOf(res)), &jerr)
	if !res.IsError || !strings.Contains(jerr.Message, missing) || !strings.Contains(jerr.Message, "no database exists yet") {
		t.Errorf("list_studios: want missing-db error, got %s", textOf(res))
	}
	for _, tool := range []string{"find_scenes", "compare_creator", "stash_import_preview", "cove_import_preview",
		"list_creators", "stash_unmatched", "cove_unmatched"} {
		if res := f.call(t, tool, nil); res.IsError {
			t.Errorf("%s should not care about the db, got %s", tool, textOf(res))
		}
	}
	prevEgress, prevFetch := egressURL, fetchLatestRelease
	t.Cleanup(func() { egressURL, fetchLatestRelease = prevEgress, prevFetch })
	egressURL = "http://127.0.0.1:1/zen"
	fetchLatestRelease = func(context.Context) (latestRelease, error) { return latestRelease{TagName: "v1"}, nil }
	tools, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	called := 0
	for _, tool := range tools.Tools {
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			continue
		}
		f.call(t, tool.Name, nil)
		called++
	}
	if called == 0 {
		t.Fatal("no read-only tools registered")
	}
	if after := snapshotTree(t, root); !slices.Equal(before, after) {
		t.Errorf("filesystem changed: %v -> %v", before, after)
	}
}

func TestMCPListStudiosNeedsConfiguredDB(t *testing.T) {
	f := newMCPFixture(t)
	res := f.call(t, "list_studios", nil)
	if !res.IsError || !strings.Contains(textOf(res), "needs a database") {
		t.Errorf("got %s", textOf(res))
	}
}

func TestMCPErrorsAreToolResultsWithCode(t *testing.T) {
	f := newMCPFixture(t)
	f.cfg.Stash = config.StashConfig{URL: "http://127.0.0.1:1"}
	f.cfg.Cove = config.CoveConfig{URL: "http://127.0.0.1:1"}
	for _, tc := range []struct {
		tool string
		args map[string]any
		code string
	}{
		{"list_scrapers", map[string]any{"match": "  "}, codeInvalidArgs},
		{"find_scenes", map[string]any{"sort": "bogus"}, codeInvalidArgs},
		{"stash_import_preview", map[string]any{}, codeStashUnreachable},
		{"cove_import_preview", map[string]any{}, codeCoveUnreachable},
		{"stash_unmatched", map[string]any{}, codeStashUnreachable},
		{"cove_unmatched", map[string]any{}, codeCoveUnreachable},
		{catalogGapsTool, map[string]any{"in": "cove"}, codeInvalidArgs},
		{catalogGapsTool, map[string]any{"in": "cove", "from_creator": []string{"Someone"}}, codeCoveUnreachable},
		{catalogDatesTool, map[string]any{"in": "stash"}, codeStashUnreachable},
		{catalogDatesTool, map[string]any{"in": "stash", "limit": 501}, codeInvalidArgs},
		{findStoresTool, map[string]any{"in": "stash"}, codeStashUnreachable},
		{findStoresTool, map[string]any{"in": "stash", "min_videos": -1}, codeInvalidArgs},
	} {
		res := f.call(t, tc.tool, tc.args)
		if !res.IsError {
			t.Errorf("%s: want isError, got %s", tc.tool, textOf(res))
			continue
		}
		var je jsonError
		if err := json.Unmarshal([]byte(textOf(res)), &je); err != nil || je.Code != tc.code || je.Message == "" {
			t.Errorf("%s: error text %q (%v), want code %s", tc.tool, textOf(res), err, tc.code)
		}
	}
}

func TestMCPToolErrorKeepsReasonAndStatus(t *testing.T) {
	err := mcpToolError(withReason(codeTransport, "blocked", errors.New("boom")))
	var je jsonError
	if jErr := json.Unmarshal([]byte(err.Error()), &je); jErr != nil || je.Code != codeTransport || je.Reason != "blocked" {
		t.Errorf("got %q (%v)", err.Error(), jErr)
	}
	if mcpToolError(nil) != nil {
		t.Error("nil must stay nil")
	}
}

func TestMCPSessionWritesNothingToStdout(t *testing.T) {
	f := newMCPFixture(t)
	srv := stashJSONServer(t, `[{"id":"7","title":"","files":[{"path":"/v/Alpha Scene.mp4","basename":"Alpha Scene.mp4"}]}]`)
	f.cfg.Stash = config.StashConfig{URL: srv.URL}
	f.cfg.DB = &f.db
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	prev := fetchLatestRelease
	t.Cleanup(func() { fetchLatestRelease = prev })
	fetchLatestRelease = func(context.Context) (latestRelease, error) { return latestRelease{TagName: "v1"}, nil }

	out := captureStdout(t, func() {
		f.call(t, "check_url", map[string]any{"url": "example.com"})
		f.call(t, "list_scrapers", map[string]any{"match": "example"})
		f.call(t, "list_studios", nil)
		f.call(t, "find_scenes", nil)
		f.call(t, "compare_creator", map[string]any{"from_creator": []string{"Someone"}})
		f.call(t, "doctor", nil)
		f.call(t, "version", nil)
		f.call(t, "stash_import_preview", nil)
		f.call(t, "cove_import_preview", nil)
		f.call(t, "list_creators", nil)
		f.call(t, "stash_unmatched", nil)
		f.call(t, "cove_unmatched", nil)
		f.call(t, "find_scenes", map[string]any{"sort": "bogus"})
	})
	if out != "" {
		t.Errorf("stdout got %d bytes: %q", len(out), out)
	}
}
