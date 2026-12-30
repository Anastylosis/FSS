package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
)

// The two calls of a full house only end when the test says so.
func TestPreviewsTakeTurns(t *testing.T) {
	started, release := make(chan string, 20), make(chan struct{})
	h := limitPreviews()(func(_ context.Context, _ string, req mcp.Request) (mcp.Result, error) {
		started <- req.(*mcp.CallToolRequest).Params.Name
		<-release
		return &mcp.CallToolResult{}, nil
	})
	var wg sync.WaitGroup
	call := func(ctx context.Context, tool, args string) *mcp.CallToolResult {
		res, err := h(ctx, "tools/call", &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{Name: tool, Arguments: json.RawMessage(args)}})
		if err != nil {
			t.Error(err)
			return &mcp.CallToolResult{}
		}
		return res.(*mcp.CallToolResult)
	}
	run := func(tool, args string) {
		wg.Go(func() { call(context.Background(), tool, args) })
	}
	run("stash_import_preview", `{}`)
	run(catalogGapsTool, ``)
	<-started
	<-started

	// A third one waits, and leaves when its caller does.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := call(ctx, "cove_unmatched", `{}`)
	if !res.IsError || !strings.Contains(textOf(res), `"code":"`+codeInterrupted+`"`) {
		t.Errorf("a cancelled wait: %+v", res)
	}
	// What loads nothing does not wait, nor does a job.
	for _, c := range [][2]string{{"stash_import_preview", `{"preview_id":"x"}`}, {"scrape", `{}`}, {jobStatusTool, `{}`}, {"find_scenes", `{}`}} {
		run(c[0], c[1])
		if got := <-started; got != c[0] {
			t.Errorf("%s started, want %s", got, c[0])
		}
	}
	run("identify_preview", `{}`)
	close(release)
	if got := <-started; got != "identify_preview" {
		t.Errorf("%s started", got)
	}
	wg.Wait()
	for tool := range heavyPreviews {
		if !slices.Contains(mcpToolNames, tool) {
			t.Errorf("no tool %s", tool)
		}
	}
}

func TestPickOnly(t *testing.T) {
	const n = 50000
	known := make([]string, n)
	for i := range known {
		known[i] = fmt.Sprint("id", i)
	}
	if got, err := pickOnly(nil, known); err != nil || len(got) != n {
		t.Errorf("%d of all, %v", len(got), err)
	}
	if got, err := pickOnly([]string{"id3", "id1"}, known); err != nil || !slices.Equal(got, []string{"id1", "id3"}) {
		t.Errorf("%v, %v", got, err)
	}
	for _, only := range [][]string{{"id1", "id2", "id1"}, {"id1", "other"}, {}} {
		if got, err := pickOnly(only, known); err == nil || toJSONError(err).Code != codeInvalidArgs {
			t.Errorf("%v: %v, %v", only, got, err)
		}
	}
}

func TestDroppedPreviewStaysDropped(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := newPreviewStore()
	s.now = func() time.Time { return now }
	take := func(v string) (string, *previewClaim) {
		t.Helper()
		id := s.add("k", v)
		_, claim, err := claimPreview[string](s, "k", id)
		if err != nil {
			t.Fatal(err)
		}
		return id, claim
	}
	is := func(want string) func(string) bool { return func(v string) bool { return v == want } }

	dropPreviews(s, is("a")) // before the claim: does not count
	a, claimA := take("a")
	b, claimB := take("b")
	newer := s.add("k", "b")
	dropPreviews(s, is("b"))
	dropPreviews(s, func(int) bool { return true }) // another type
	claimA.back()
	claimB.back()
	if _, err := lookPreview[string](s, "k", a); err != nil {
		t.Errorf("a: %v", err)
	}
	for _, id := range []string{b, newer} {
		if _, err := lookPreview[string](s, "k", id); err == nil {
			t.Errorf("%s came back after its site was previewed again", id)
		}
	}
	now = now.Add(previewLife)
	s.add("k", "c")
	if len(s.drops) != 0 {
		t.Errorf("%d drops kept for good", len(s.drops))
	}
}

func TestPreviewClaimExpires(t *testing.T) {
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	s := newPreviewStore()
	s.now = func() time.Time { return now }
	_, claim, err := claimPreview[int](s, "k", s.add("k", 1))
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(previewLife - 1)
	if err := claim.expired(); err != nil {
		t.Error(err)
	}
	now = now.Add(1)
	if je := toJSONError(claim.expired()); je == nil || je.Code != codeInvalidArgs || !strings.Contains(je.Message, "nothing was done") {
		t.Errorf("%+v", je)
	}
	if err := (*previewClaim)(nil).expired(); err != nil {
		t.Error(err)
	}
}

// moveClock makes the previews of a running server older.
func moveClock(r *jobRegistry, by time.Duration) {
	r.previews.mu.Lock()
	defer r.previews.mu.Unlock()
	now := r.previews.now
	r.previews.now = func() time.Time { return now().Add(by) }
}

// A job that waited longer than its preview lives does nothing.
func TestMCPQueuedChangeChecksItsPreviewAgain(t *testing.T) {
	onBothForgetStores(t, func(t *testing.T, r *changeRig, state func(string) string, _ func()) {
		before := state(targetURL)
		p := answer[forgetPreviewResult](r, forgetPreviewTool, toolArgs{"studios": []string{targetURL}})
		turn := r.jobs.gate.join() // a long job
		job := answer[changeOutput](r, forgetTool, toolArgs{"preview_id": p.PreviewID, "background": true}).Job
		moveClock(r.jobs, previewLife)
		turn.leave()
		r.awaitEnd(job.ID)
		var st jobStatusResult
		r.ok(jobStatusTool, toolArgs{"id": job.ID}, &st)
		if st.Job.State != jobFailed || st.Job.Error == nil || st.Job.Error.Code != codeInvalidArgs || !strings.Contains(st.Job.Error.Message, "expired") {
			t.Errorf("%+v, %+v", st.Job, st.Job.Error)
		}
		same(t, "target", state(targetURL), before)
	})
}

func TestMCPQueuedMarketplaceScrapeChecksItsPreviewAgain(t *testing.T) {
	site, db := discoverSite(t, false)
	f := newMarketServer(t, site, db)
	p := f.preview(nil)
	turn := f.jobs.gate.join()
	job := f.scrape(map[string]any{"preview_id": p.PreviewID})
	moveClock(f.jobs, previewLife)
	turn.leave()
	f.awaitEnd(job.ID)
	var st jobStatusResult
	f.ok(jobStatusTool, toolArgs{"id": job.ID}, &st)
	if st.Job.State != jobFailed || st.Job.Error == nil || st.Job.Error.Code != codeInvalidArgs || !strings.Contains(st.Job.Error.Message, "expired") {
		t.Errorf("%+v, %+v", st.Job, st.Job.Error)
	}
	site.mu.Lock()
	defer site.mu.Unlock()
	if len(site.delays) != 0 {
		t.Errorf("%d creators were scraped", len(site.delays))
	}
}

// Every tool that says it only reads leaves a database of an older fss alone.
func TestMCPReadToolsDoNotUpgrade(t *testing.T) {
	forgetEnv(t)
	prev := egressURL
	t.Cleanup(func() { egressURL = prev })
	egressURL = "http://127.0.0.1:1/zen"
	site, _ := discoverSite(t, false)
	db := copyFixture(t, oldSchemaFixtures[0], t.TempDir())
	want, err := os.ReadFile(db)
	if err != nil {
		t.Fatal(err)
	}
	c := config.Defaults()
	allowAll(c)
	c.OutDir, c.DB = t.TempDir(), &db
	c.CreatorsDir = t.TempDir()
	if err := os.WriteFile(filepath.Join(c.CreatorsDir, "a.yaml"), []byte("name: Pat Example\nstores:\n  - url: "+fixtureStudio+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.MCP.IdentifyDirs = map[string]string{"movies": t.TempDir()}
	dead := "http://127.0.0.1:1"
	c.Stash.URL, c.Cove.URL = dead, dead
	cs := connectMCPDB(t, c, db)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	args := map[string]map[string]any{
		"check_url": {"url": fixtureStudio}, "detect_platform": nil, "version": nil, jobStatusTool: nil, "list_scrapers": {"match": "x"},
		testScraperTool: nil,
		"list_studios":  {}, "list_creators": {}, "find_scenes": {}, "doctor": {}, "compare_creator": {}, catalogGapsTool: {"from_performer": []string{"x"}, "in": "stash"},
		"stash_unmatched": {}, "cove_unmatched": {}, "stash_import_preview": {}, "cove_import_preview": {}, "identify_preview": {"library": "movies"},
		catalogDatesTool: {"in": "stash"}, findStoresTool: {"in": "stash"}, "stash_revert_preview": nil, "cove_revert_preview": nil,
		forgetPreviewTool: {"studios": []string{fixtureStudio}}, listForgottenTool: {}, marketplacePreviewTool: {"url": site.root()},
	}
	refuses := []string{"list_studios", "list_creators", "find_scenes", "doctor", "compare_creator", "stash_import_preview", "cove_import_preview",
		"identify_preview", catalogGapsTool, catalogDatesTool, findStoresTool, marketplacePreviewTool, forgetPreviewTool}
	for _, tool := range res.Tools {
		in, known := args[tool.Name]
		if !tool.Annotations.ReadOnlyHint && tool.Name != marketplacePreviewTool {
			continue
		}
		if !known {
			t.Errorf("%s: this test does not know its arguments", tool.Name)
			continue
		}
		if in == nil {
			continue // has nothing to do with the database
		}
		text, err := jobsCall(context.Background(), cs, tool.Name, in, new(any))
		if slices.Contains(refuses, tool.Name) {
			var je jsonError
			if err == nil || json.Unmarshal([]byte(text), &je) != nil || je.Code != codeError || !strings.Contains(je.Message, "fss list-studios") {
				t.Errorf("%s: %s, %v", tool.Name, text, err)
			}
		}
		if got, err := os.ReadFile(db); err != nil || !bytes.Equal(got, want) {
			t.Fatalf("%s changed the database (%v)", tool.Name, err)
		}
		if _, err := os.Stat(db + ".migrate.lock"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left a migration lock", tool.Name)
		}
	}
	if n := site.total(); n != 0 {
		t.Errorf("%d requests for a preview that cannot be made", n)
	}
	// Once upgraded, as the message says, it is read.
	if _, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: &db}); err != nil {
		t.Fatal(err)
	}
	if text, err := jobsCall(context.Background(), cs, "list_studios", nil, new(any)); err != nil {
		t.Error(text)
	}
}
