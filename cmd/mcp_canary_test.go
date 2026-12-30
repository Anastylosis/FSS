package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

func TestMCPTestScraper(t *testing.T) {
	registerCanaries()
	root := t.TempDir()
	db := filepath.Join(root, "none.db")
	c := &config.Config{OutDir: root, DB: &db}
	f := &mcpFixture{cfg: c, session: connectMCP(t, c)}
	var out checkResult
	stdout := captureStdout(t, func() { f.callOK(t, testScraperTool, map[string]any{"url": canaryURL, "scenes": 5}, &out) })
	if stdout != "" {
		t.Errorf("stdout got %q", stdout)
	}
	want, err := canaryCore(context.Background(), c, canaryOpts{url: canaryURL, scenes: 5})
	if err != nil || out.Canary == nil {
		t.Fatalf("%v, %+v", err, out)
	}
	out.Canary.ElapsedSeconds, want.Canary.ElapsedSeconds = 0, 0
	same(t, "the result", out, want)

	out = checkResult{}
	f.callOK(t, testScraperTool, map[string]any{"url": canaryURL}, &out)
	if out.Canary.Requested != testScraperDefaultScenes || out.Canary.Scenes != testScraperDefaultScenes {
		t.Errorf("without scenes: %+v", out.Canary)
	}
	if got := snapshotTree(t, root); len(got) != 1 {
		t.Errorf("files were written: %v", got)
	}
}

func TestMCPTestScraperErrors(t *testing.T) {
	registerCanaries()
	s := useMarketplace(t, "a")
	f := newMCPFixture(t)
	for _, tc := range []struct {
		name string
		args map[string]any
		code string
		text string
	}{
		{"no scene", map[string]any{"url": canaryDeadURL}, codeParse, "video grid not found"},
		{"unsupported", map[string]any{"url": "https://nobody-scrapes-this.example"}, codeUnsupportedURL, "no scraper handles"},
		{"negative", map[string]any{"url": canaryURL, "scenes": -1}, codeInvalidArgs, "between 1 and 50"},
		{"too many", map[string]any{"url": canaryURL, "scenes": testScraperMaxScenes + 1}, codeInvalidArgs, "between 1 and 50"},
		{"marketplace", map[string]any{"url": s.root()}, codeUnsupportedURL, "whole marketplace"},
	} {
		res := f.call(t, testScraperTool, tc.args)
		je := errorCodeOf(t, res)
		if je.Code != tc.code || !strings.Contains(je.Message, tc.text) {
			t.Errorf("%s: %+v", tc.name, je)
		}
		if (je.Reason == "marketplace_root") != (tc.name == "marketplace") {
			t.Errorf("%s: reason %q", tc.name, je.Reason)
		}
		var body struct{ Canary *canaryResult }
		if err := json.Unmarshal([]byte(textOf(res)), &body); err != nil {
			t.Fatal(err)
		}
		if (body.Canary != nil) != (tc.name == "no scene") || body.Canary != nil && body.Canary.Failures.Parse != 1 {
			t.Errorf("%s: %s", tc.name, textOf(res))
		}
	}
	if s.listCalls() != 0 || s.sceneHits() != 0 {
		t.Error("the marketplace was asked")
	}
}

func TestMCPTestScraperDefaultMatchesTheCLI(t *testing.T) {
	if def := checkCmd.Flags().Lookup("scenes").DefValue; def != strconv.Itoa(testScraperDefaultScenes) {
		t.Errorf("fss check --canary stops after %s scenes, %s after %d", def, testScraperTool, testScraperDefaultScenes)
	}
	doc, err := os.ReadFile("../docs/mcp.md")
	if err != nil {
		t.Fatal(err)
	}
	f := newMCPFixture(t)
	res, err := f.session.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(res.Tools, func(tool *mcp.Tool) bool { return tool.Name == testScraperTool })
	schema, _ := json.Marshal(res.Tools[i].InputSchema)
	for where, text := range map[string]string{"docs/mcp.md": string(doc), "the input schema": string(schema)} {
		m := regexp.MustCompile(`1 to (\d+) \(default 20\)`).FindStringSubmatch(text)
		if m == nil || m[1] != strconv.Itoa(testScraperMaxScenes) {
			t.Errorf("%s: %v, want 1 to %d (default %d)", where, m, testScraperMaxScenes, testScraperDefaultScenes)
		}
	}
}

func TestMCPTestScraperCancelled(t *testing.T) {
	ctl := mcpsHold(mcpsPrefix + "test-hold")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-ctl.started
		cancel()
	}()
	gate := &writeGate{}
	handler := testScraperHandler(&config.Config{}, gate)
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}
	// The second scene may still be on its way when the call is cancelled.
	_, _, err := handler(ctx, req, testScraperInput{URL: mcpsPrefix + "test-hold"})
	var te *testScraperError
	if !errors.As(err, &te) || te.je.Code != codeInterrupted || te.canary.Scenes < 1 || te.canary.Scenes > 2 {
		t.Fatalf("err = %v", err)
	}
	// A call that waits for its turn can be cancelled too, and starts nothing.
	gate.join()
	_, _, err = handler(ctx, req, testScraperInput{URL: mcpsPrefix + "test-never"})
	if err == nil || toJSONError(err).Code != codeInterrupted {
		t.Errorf("waiting call: %v", err)
	}
	if !mcpsTime(mcpsSc.start, mcpsPrefix+"test-never").IsZero() {
		t.Error("a cancelled call started the scraper")
	}
}

func TestMCPTestScraperProgress(t *testing.T) {
	registerCanaries()
	got := make(chan *mcp.ProgressNotificationParams, 10)
	cs, _ := mcpsSession(t, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		got <- r.Params
	}})
	params := &mcp.CallToolParams{Name: testScraperTool, Arguments: map[string]any{"url": canaryURL, "scenes": 3}}
	params.SetProgressToken("tok")
	if res, err := cs.CallTool(context.Background(), params); err != nil || res.IsError {
		t.Fatalf("%v %+v", err, res)
	}
	for i := 1; i <= 3; i++ {
		if p := <-got; p.Progress != float64(i) || p.Total != 3 {
			t.Errorf("notification %d: %+v", i, p)
		}
	}
}
