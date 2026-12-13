package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const mcpsPrefix = "https://mcps.example/"

// mcpsCtl steers one URL: with hold set the scraper emits its scenes, closes
// started, then waits for release or cancellation.
type mcpsCtl struct {
	hold    bool
	started chan struct{}
	release chan struct{}
}

type mcpsScraper struct {
	mu         sync.Mutex
	ctl        map[string]*mcpsCtl
	start, end map[string]time.Time
}

func (m *mcpsScraper) ID() string               { return "mcps" }
func (m *mcpsScraper) Patterns() []string       { return nil }
func (m *mcpsScraper) MatchesURL(s string) bool { return strings.HasPrefix(s, mcpsPrefix) }

func (m *mcpsScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	m.mu.Lock()
	m.start[u] = time.Now()
	ctl := m.ctl[u]
	m.mu.Unlock()
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		defer func() {
			m.mu.Lock()
			m.end[u] = time.Now()
			m.mu.Unlock()
		}()
		for i := 0; i < 2; i++ {
			s := models.Scene{ID: string(rune('a' + i)), SiteID: "mcps", StudioURL: u, Title: "t", URL: u + "/s", ScrapedAt: time.Now().UTC()}
			select {
			case ch <- scraper.Scene(s):
			case <-ctx.Done():
				return
			}
		}
		if ctl != nil && ctl.hold {
			close(ctl.started)
			select {
			case <-ctl.release:
			case <-ctx.Done():
			}
		}
	}()
	return ch, nil
}

var mcpsSc = &mcpsScraper{ctl: map[string]*mcpsCtl{}, start: map[string]time.Time{}, end: map[string]time.Time{}}

func init() { scraper.Register(mcpsSc) }

func mcpsHold(url string) *mcpsCtl {
	c := &mcpsCtl{hold: true, started: make(chan struct{}), release: make(chan struct{})}
	mcpsSc.mu.Lock()
	mcpsSc.ctl[url] = c
	mcpsSc.mu.Unlock()
	return c
}

func mcpsTime(m map[string]time.Time, url string) time.Time {
	mcpsSc.mu.Lock()
	defer mcpsSc.mu.Unlock()
	return m[url]
}

func mcpsSession(t *testing.T, opts *mcp.ClientOptions) (*mcp.ClientSession, string) {
	t.Helper()
	t.Setenv("FSS_NO_NOTICES", "1")
	dir := t.TempDir()
	c := &config.Config{OutDir: dir, Output: "json", CreatorsDir: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(c).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, opts).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, dir
}

func mcpsDecode(t *testing.T, res *mcp.CallToolResult) scrapeOutput {
	t.Helper()
	b, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	var out scrapeOutput
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("decoding %s: %v", b, err)
	}
	return out
}

func TestMCPScrapeSucceeds(t *testing.T) {
	cs, dir := mcpsSession(t, nil)
	u1, u2 := mcpsPrefix+"ok1", mcpsPrefix+"ok2"
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{u1, u2}}})
	if err != nil || res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	out := mcpsDecode(t, res)
	if out.Summary.Targets != 2 || out.Summary.Saved != 2 || len(out.Targets) != 2 {
		t.Fatalf("out = %+v", out)
	}
	for _, r := range out.Targets {
		if r.Status != statusSaved || r.Mode != "incremental" || r.ScenesSaved != 2 {
			t.Errorf("target = %+v", r)
		}
	}
	got, err := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(u1))
	if err != nil || len(got) != 2 {
		t.Errorf("file: %d scenes, err %v", len(got), err)
	}
}

func TestMCPScrapeToolMetadata(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "scrape" {
			continue
		}
		a := tool.Annotations
		if a.ReadOnlyHint || a.IdempotentHint || a.DestructiveHint == nil || *a.DestructiveHint || a.OpenWorldHint == nil || !*a.OpenWorldHint {
			t.Errorf("annotations = %+v", a)
		}
		return
	}
	t.Error("scrape tool not listed")
}

func TestMCPScrapeNothingToScrape(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{}})
	if err != nil || !res.IsError || !strings.Contains(textOf(res), codeInvalidArgs) {
		t.Errorf("err=%v res=%+v", err, res)
	}
}

func TestMCPScrapeProgressInOrder(t *testing.T) {
	var mu sync.Mutex
	var got []*mcp.ProgressNotificationParams
	cs, _ := mcpsSession(t, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Params)
	}})
	u1, u2, u3 := mcpsPrefix+"p1", mcpsPrefix+"p2", mcpsPrefix+"p3"
	p := &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{u1, u2, u3}}}
	p.SetProgressToken("tok")
	if res, err := cs.CallTool(context.Background(), p); err != nil || res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		n := len(got)
		mu.Unlock()
		if n >= 3 || time.Now().After(deadline) {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 3 {
		t.Fatalf("got %d notifications", len(got))
	}
	for i, u := range []string{u1, u2, u3} {
		n := got[i]
		if n.ProgressToken != "tok" || n.Progress != float64(i+1) || n.Total != 3 ||
			!strings.Contains(n.Message, u) || !strings.Contains(n.Message, "saved") {
			t.Errorf("notification %d = %+v", i, n)
		}
	}
}

func TestMCPScrapeCancelInterrupted(t *testing.T) {
	cs, dir := mcpsSession(t, nil)
	hold, after := mcpsPrefix+"hold-cancel", mcpsPrefix+"after-cancel"
	ctl := mcpsHold(hold)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-ctl.started
		cancel()
	}()
	// The client abandons a cancelled call, so the server's view is checked
	// on disk and through a second call that waits for the gate.
	_, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{hold, after}}})
	if err == nil {
		t.Fatal("expected the cancelled call to fail on the client")
	}
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{mcpsPrefix + "next"}}}); err != nil {
		t.Fatal(err)
	}
	got, err := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(hold))
	if err != nil || len(got) != 2 {
		t.Errorf("partial file: %d scenes, err %v", len(got), err)
	}
	if _, err := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(after)); err != nil {
		t.Logf("skipped target left no file: %v", err)
	}
	if matches, _ := filepath.Glob(filepath.Join(dir, "*")); len(matches) == 0 {
		t.Error("no files written")
	}
}

// A client abandons a cancelled call, so the error result is checked on the
// handler itself.
func TestMCPScrapeCancelErrorShape(t *testing.T) {
	t.Setenv("FSS_NO_NOTICES", "1")
	c := &config.Config{OutDir: t.TempDir(), Output: "json", CreatorsDir: t.TempDir()}
	hold, after := mcpsPrefix+"hold-shape", mcpsPrefix+"after-shape"
	ctl := mcpsHold(hold)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-ctl.started
		cancel()
	}()
	req := &mcp.CallToolRequest{Params: &mcp.CallToolParamsRaw{}}
	_, _, err := scrapeHandler(c, make(scrapeGate, 1))(ctx, req, scrapeInput{URLs: []string{hold, after}})
	var se *scrapeToolError
	if !errors.As(err, &se) || se.je.Code != codeInterrupted || !se.out.Summary.Interrupted {
		t.Fatalf("err = %v", err)
	}
	var decoded struct {
		Code    string
		Targets []scrapeTargetResult
	}
	if err := json.Unmarshal([]byte(err.Error()), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Code != codeInterrupted || len(decoded.Targets) != 2 ||
		decoded.Targets[0].Status != statusInterrupted || decoded.Targets[1].Status != statusSkipped {
		t.Errorf("decoded = %+v", decoded)
	}
}

func TestMCPScrapeSerialised(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	first, second := mcpsPrefix+"ser1", mcpsPrefix+"ser2"
	ctl := mcpsHold(first)
	call := func(u string) chan error {
		ch := make(chan error, 1)
		go func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{u}}})
			if err == nil && res.IsError {
				err = &toolError{je: &jsonError{Message: textOf(res)}}
			}
			ch <- err
		}()
		return ch
	}
	d1 := call(first)
	<-ctl.started
	d2 := call(second)
	time.Sleep(150 * time.Millisecond)
	if !mcpsTime(mcpsSc.start, second).IsZero() {
		t.Fatal("second scrape started while the first was running")
	}
	close(ctl.release)
	for _, d := range []chan error{d1, d2} {
		if err := <-d; err != nil {
			t.Fatal(err)
		}
	}
	if mcpsTime(mcpsSc.start, second).Before(mcpsTime(mcpsSc.end, first)) {
		t.Error("second scrape started before the first ended")
	}
}

func TestMCPScrapeWaitingCallCancellable(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	first, waiter := mcpsPrefix+"wait1", mcpsPrefix+"wait2"
	ctl := mcpsHold(first)
	d1 := make(chan error, 1)
	go func() {
		_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{first}}})
		d1 <- err
	}()
	<-ctl.started
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{waiter}}}); err == nil {
		t.Error("cancelled waiter should fail")
	}
	close(ctl.release)
	if err := <-d1; err != nil {
		t.Fatal(err)
	}
	// Give the server a moment to run the waiter's cancelled handler, then
	// check it never scraped.
	time.Sleep(100 * time.Millisecond)
	if !mcpsTime(mcpsSc.start, waiter).IsZero() {
		t.Error("cancelled waiter still scraped")
	}
}

func TestMCPScrapeWritesNothingToStdout(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	out := captureStdout(t, func() {
		for _, args := range []map[string]any{
			{"urls": []string{mcpsPrefix + "so1"}},
			{},
		} {
			if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: args}); err != nil {
				t.Error(err)
			}
		}
	})
	if out != "" {
		t.Errorf("stdout got %d bytes: %q", len(out), out)
	}
}

const mcpxPrefix = "https://mcpx.example/"

// mcpxScraper panics for ".../panic", and otherwise sends one scene followed
// by a fetch error, which makes collectScenes print its warnings.
type mcpxScraper struct{}

func (mcpxScraper) ID() string               { return "mcpx" }
func (mcpxScraper) Patterns() []string       { return nil }
func (mcpxScraper) MatchesURL(s string) bool { return strings.HasPrefix(s, mcpxPrefix) }

func (mcpxScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	if strings.HasSuffix(u, "panic") {
		panic("boom")
	}
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		s := models.Scene{ID: "1", SiteID: "mcpx", StudioURL: u, Title: "t", URL: u + "/s", ScrapedAt: time.Now().UTC()}
		for _, r := range []scraper.SceneResult{scraper.Scene(s), scraper.Error(errors.New("fetch failed"))} {
			select {
			case ch <- r:
			case <-ctx.Done():
				return
			}
		}
	}()
	return ch, nil
}

func init() { scraper.Register(mcpxScraper{}) }

func TestMCPScrapeErrorResultsWriteNothingToStdout(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	var res *mcp.CallToolResult
	out := captureStdout(t, func() {
		var err error
		res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{mcpxPrefix + "err"}}})
		if err != nil {
			t.Error(err)
		}
	})
	if out != "" {
		t.Errorf("stdout got %d bytes: %q", len(out), out)
	}
	if res == nil || textOf(res) == "" && res.StructuredContent == nil {
		t.Errorf("no result: %+v", res)
	}
}

func TestMCPScrapePanicBecomesToolErrorAndReleasesGate(t *testing.T) {
	cs, _ := mcpsSession(t, nil)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{mcpxPrefix + "panic"}}})
	if err != nil || !res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	var je jsonError
	if err := json.Unmarshal([]byte(textOf(res)), &je); err != nil || je.Code != codeError || !strings.Contains(je.Message, "scrape") {
		t.Errorf("error text %q (%v)", textOf(res), err)
	}
	// A second call would hang if the gate were still held.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{mcpsPrefix + "after-panic"}}})
	if err != nil || res.IsError {
		t.Errorf("gate not released: err=%v res=%+v", err, res)
	}
}

func TestMCPGuardRecoversPanic(t *testing.T) {
	h := guard("demo", func(context.Context, *mcp.CallToolRequest, emptyInput) (*mcp.CallToolResult, versionResult, error) {
		panic("x")
	})
	_, _, err := h(context.Background(), nil, emptyInput{})
	var je jsonError
	if err == nil || json.Unmarshal([]byte(err.Error()), &je) != nil || je.Code != codeError || !strings.Contains(je.Message, "demo") {
		t.Errorf("err = %v", err)
	}
}

func TestMCPScrapeNoProgressAfterCancel(t *testing.T) {
	var mu sync.Mutex
	var msgs []string
	cs, _ := mcpsSession(t, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		mu.Lock()
		defer mu.Unlock()
		msgs = append(msgs, r.Params.Message)
	}})
	hold, after := mcpsPrefix+"hold-prog", mcpsPrefix+"after-prog"
	ctl := mcpsHold(hold)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-ctl.started
		cancel()
	}()
	p := &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{hold, after}}}
	p.SetProgressToken("tok")
	_, _ = cs.CallTool(ctx, p)
	// The follow-up call waits for the gate, so the cancelled one has finished.
	if _, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{mcpsPrefix + "next-prog"}}}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	for _, m := range msgs {
		if strings.Contains(m, hold) || strings.Contains(m, after) {
			t.Errorf("progress sent after cancel: %q", m)
		}
	}
}

func TestMCPScrapeCreatorsProgressOmitsTotal(t *testing.T) {
	var mu sync.Mutex
	var got []*mcp.ProgressNotificationParams
	t.Setenv("FSS_NO_NOTICES", "1")
	cdir := t.TempDir()
	yaml := "name: Pat\nstores:\n  - url: " + mcpsPrefix + "cr1\n"
	if err := os.WriteFile(filepath.Join(cdir, "pat.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	c := &config.Config{OutDir: t.TempDir(), Output: "json", CreatorsDir: cdir}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newMCPServer(c).Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "t", Version: "0"}, &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, r *mcp.ProgressNotificationClientRequest) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Params)
	}}).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	p := &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"creators": []string{"Pat"}}}
	p.SetProgressToken("tok")
	if res, err := cs.CallTool(ctx, p); err != nil || res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	time.Sleep(100 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) == 0 {
		t.Fatal("no progress")
	}
	for _, n := range got {
		if n.Total != 0 {
			t.Errorf("total = %v, want unset", n.Total)
		}
	}
}

func TestMCPScrapeWorkersClamped(t *testing.T) {
	for _, tc := range []struct{ in, want int }{{0, 0}, {-3, 0}, {4, 4}, {999, maxScrapeWorkers}} {
		if got := clampWorkers(tc.in); got != tc.want {
			t.Errorf("clampWorkers(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestMCPScrapeRefusesRelativeOutDirWithoutDatabase(t *testing.T) {
	for _, tc := range []struct {
		name string
		c    *config.Config
		ok   bool
	}{
		{"relative", &config.Config{OutDir: "."}, false},
		{"unset", &config.Config{}, false},
		{"absolute", &config.Config{OutDir: t.TempDir()}, true},
		{"relative with database", &config.Config{OutDir: ".", DB: config.DBRef("default")}, true},
	} {
		err := requireScrapeDestination(tc.c)
		if (err == nil) != tc.ok {
			t.Errorf("%s: err = %v, want ok=%v", tc.name, err, tc.ok)
		}
	}

	c := &config.Config{OutDir: ".", CreatorsDir: t.TempDir()}
	res := connectMCP(t, c)
	out, err := res.CallTool(context.Background(), &mcp.CallToolParams{Name: "scrape", Arguments: map[string]any{"urls": []string{mcpsPrefix + "x"}}})
	if err != nil || !out.IsError || !strings.Contains(textOf(out), "out_dir") {
		t.Fatalf("scrape with a relative out_dir: %v %+v", err, out)
	}
}
