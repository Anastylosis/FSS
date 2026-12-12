package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const (
	gpSaved  = "https://gp-saved.example"
	gpRefuse = "https://gp-refuse.example"
)

// gpScraper reports a total, one parse failure and three scenes for gpSaved,
// and nothing at all for gpRefuse.
type gpScraper struct{}

func (gpScraper) ID() string         { return "gpscript" }
func (gpScraper) Patterns() []string { return nil }
func (gpScraper) MatchesURL(s string) bool {
	return s == gpSaved || s == gpRefuse
}
func (gpScraper) ListScenes(_ context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult, 8)
	if u == gpSaved {
		ch <- scraper.Progress(3)
		for i := 1; i <= 3; i++ {
			ch <- scraper.Scene(models.Scene{ID: fmt.Sprint(i), SiteID: "gpscript", StudioURL: u, Title: fmt.Sprint("T", i), URL: fmt.Sprintf("%s/v/%d", u, i)})
			if i == 1 {
				ch <- scraper.Error(scraper.ParseError(u+"/v/x", errors.New("video block missing")))
			}
		}
	}
	close(ch)
	return ch, nil
}

var gpOnce sync.Once

// fakeClock advances step on every call, so the rate limiter is deterministic.
func fakeClock(step time.Duration) func() time.Time {
	var mu sync.Mutex
	t := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		t = t.Add(step)
		return t
	}
}

func runProgressGolden(t *testing.T) string {
	t.Helper()
	gpOnce.Do(func() { scraper.Register(gpScraper{}) })
	old := progressClock
	progressClock = fakeClock(600 * time.Millisecond)
	defer func() { progressClock = old }()

	dir := t.TempDir()
	stored := []models.Scene{{ID: "s1", SiteID: "gpscript", StudioURL: gpRefuse, Title: "Old", URL: gpRefuse + "/v/s1"}}
	if err := store.NewFlat(dir, []string{"json"}).Save(store.KeyFor(gpRefuse), stored); err != nil {
		t.Fatal(err)
	}
	out, err := runGolden(t, "scrape", "--delay", "0", "--db=", "--creators-dir", t.TempDir(), "--out-dir", dir,
		"--output", "json", "--full", "--format", "json", "--progress", gpSaved, "https://example.com/x", gpRefuse)
	if exitCodeOf(err) != ExitFailure {
		t.Fatalf("exit code %d (%v), want %d", exitCodeOf(err), err, ExitFailure)
	}
	return normalizeOut(out, dir)
}

func TestGoldenScrapeProgress(t *testing.T) {
	out := runProgressGolden(t)
	checkGolden(t, "scrape_progress.json.golden", out)
	checkStreamOrder(t, out)
}

type streamLine struct {
	Type   string          `json:"type"`
	Result json.RawMessage `json:"result"`
}

// checkStreamOrder asserts the documented guarantees: a target's start comes
// before its progress lines, its final progress comes right before its target
// line, and the summary is last.
func checkStreamOrder(t *testing.T, out string) {
	t.Helper()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	cur := ""
	sawFinal := false
	for i, l := range lines {
		var sl streamLine
		if err := json.Unmarshal([]byte(l), &sl); err != nil {
			t.Fatalf("line %d is not JSON: %q", i, l)
		}
		var r struct {
			URL   string `json:"url"`
			Final bool   `json:"final"`
		}
		_ = json.Unmarshal(sl.Result, &r)
		switch sl.Type {
		case lineStart:
			cur, sawFinal = r.URL, false
		case lineTotal, lineProgress:
			if r.URL != cur || sawFinal {
				t.Errorf("line %d: %s for %q outside its target (current %q, final seen %v)", i, sl.Type, r.URL, cur, sawFinal)
			}
			sawFinal = r.Final
		case lineTarget:
			if r.URL == cur && !sawFinal {
				t.Errorf("line %d: target %q without a final progress line before it", i, r.URL)
			}
			if r.URL == cur {
				prev := lines[i-1]
				if !strings.Contains(prev, `"type":"progress"`) || !strings.Contains(prev, `"final":true`) {
					t.Errorf("line %d: target not directly after its final progress: %q", i, prev)
				}
			}
			cur = ""
		case lineSummary:
			if i != len(lines)-1 {
				t.Errorf("summary at line %d of %d", i, len(lines))
			}
		}
	}
	if !strings.Contains(lines[len(lines)-1], `"type":"summary"`) {
		t.Errorf("last line is not the summary: %q", lines[len(lines)-1])
	}
}

func TestScrapeProgress_requiresFormatJSON(t *testing.T) {
	_, err := runGolden(t, "scrape", "--progress", "--db=", "--out-dir", t.TempDir(), gpSaved)
	if err == nil || !strings.Contains(err.Error(), "--progress requires --format json") || toJSONError(err).Code != codeInvalidArgs {
		t.Fatalf("err = %v", err)
	}

	o, sink := pkgbOpts(t, t.TempDir(), pkgbFast+"pj")
	o.machine, o.progress = false, true
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err == nil || toJSONError(err).Code != codeInvalidArgs {
		t.Errorf("core: err = %v", err)
	}
	if len(sink.ev) != 0 {
		t.Errorf("text-mode core emitted %d events", len(sink.ev))
	}
}

// Without --progress the stream is target lines and a summary only; this is
// also what the MCP server, which never sets progress, receives.
func TestScrapeProgress_offByDefault(t *testing.T) {
	o, sink := pkgbOpts(t, t.TempDir(), pkgbFast+"off1", pkgbFast+"off2")
	if _, err := scrapeCore(context.Background(), pkgbCfg(), o); err != nil {
		t.Fatal(err)
	}
	for _, e := range sink.ev {
		if e.typ != lineTarget && e.typ != lineSummary {
			t.Errorf("unexpected %s event", e.typ)
		}
	}
}

func TestRunEvents_rateLimit(t *testing.T) {
	var now time.Time
	var got []scrapeProgressResult
	ev := newRunEvents(func(typ string, _ bool, r any, _ *jsonError) {
		if typ == lineProgress {
			got = append(got, r.(scrapeProgressResult))
		}
	}, func() time.Time { return now })

	now = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	ev.start(scrapeStartResult{URL: "u"})
	step := func(d time.Duration, n int) { now = now.Add(d); ev.scene(n) }
	step(100*time.Millisecond, 1) // 0.1s: too soon
	step(899*time.Millisecond, 2) // 0.999s: too soon
	step(time.Millisecond, 3)     // 1.0s: emitted
	step(500*time.Millisecond, 4) // 0.5s after the last: too soon
	step(500*time.Millisecond, 5) // 1.0s: emitted
	step(10*time.Second, 6)       // a long gap emits once, not once per second missed
	step(100*time.Millisecond, 7) // too soon
	ev.done()
	var scenes []int
	for _, p := range got {
		scenes = append(scenes, p.Scenes)
	}
	if fmt.Sprint(scenes) != "[3 5 6 7]" || !got[len(got)-1].Final {
		t.Errorf("progress lines at %v (final %+v)", scenes, got[len(got)-1])
	}

	// The window restarts with each target.
	got = nil
	ev.start(scrapeStartResult{URL: "v"})
	step(999*time.Millisecond, 1)
	if len(got) != 0 {
		t.Errorf("second target emitted early: %+v", got)
	}
}

func TestRunEvents_nilIsInert(t *testing.T) {
	var ev *runEvents
	ev.start(scrapeStartResult{})
	ev.setTotal(1)
	ev.scene(1)
	ev.done()
	ev.warning(levelWarn, "x", "y")
	scrapeWarn(context.Background(), nil, levelWarn, "x", "y")
}

func TestWarnMessage(t *testing.T) {
	for in, want := range map[string]string{
		"\r" + "warning: page 3: timeout\n":                                     "page 3: timeout",
		"\n[warn] site: re-saw 1 of 20\n       this is an authoritative save\n": "site: re-saw 1 of 20 this is an authoritative save",
		"  note: stored scenes span 2 sites\n":                                  "stored scenes span 2 sites",
		"[notice] --delay 500ms now spaces the whole run\n":                     "--delay 500ms now spaces the whole run",
	} {
		if got := warnMessage(in); got != want {
			t.Errorf("warnMessage(%q) = %q, want %q", in, got, want)
		}
	}
}

// gateWriter blocks every Write until release is closed.
type gateWriter struct {
	release chan struct{}
	mu      sync.Mutex
	buf     bytes.Buffer
}

func (g *gateWriter) Write(p []byte) (int, error) {
	<-g.release
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buf.Write(p)
}

func TestLineStream_slowConsumerDropsOnlyProgress(t *testing.T) {
	gw := &gateWriter{release: make(chan struct{})}
	ls := newLineStream(gw, nil)

	// With the writer stuck, droppable lines must never block the scrape.
	filled := make(chan struct{})
	go func() {
		defer close(filled)
		for i := 0; i < 10*lineStreamDepth; i++ {
			ls.emit(lineProgress, true, scrapeProgressResult{URL: "u", Scenes: i}, nil)
		}
	}()
	select {
	case <-filled:
	case <-time.After(30 * time.Second):
		t.Fatal("progress lines blocked behind a stuck consumer")
	}

	// Lines that matter wait for room instead; release the consumer meanwhile.
	sent := make(chan struct{})
	go func() {
		defer close(sent)
		for i := 0; i < 3*lineStreamDepth; i++ {
			ls.emit(lineWarning, true, scrapeWarningResult{Level: levelWarn, Code: "w", Message: fmt.Sprint(i)}, nil)
		}
		ls.emit(lineProgress, true, scrapeProgressResult{URL: "u", Scenes: 99, Final: true}, nil)
		ls.emit(lineTarget, true, scrapeTargetResult{URL: "u", Status: statusSaved}, nil)
		ls.emit(lineSummary, true, scrapeSummaryResult{Targets: 1, Saved: 1}, nil)
	}()
	close(gw.release)
	<-sent
	ls.close()

	lines := strings.Split(strings.TrimSpace(gw.buf.String()), "\n")
	var warnings []string
	progress := 0
	for _, l := range lines {
		var sl streamLine
		if err := json.Unmarshal([]byte(l), &sl); err != nil {
			t.Fatalf("torn line %q", l)
		}
		switch sl.Type {
		case lineWarning:
			var w scrapeWarningResult
			_ = json.Unmarshal(sl.Result, &w)
			warnings = append(warnings, w.Message)
		case lineProgress:
			progress++
		}
	}
	if len(warnings) != 3*lineStreamDepth {
		t.Fatalf("got %d warnings, want %d", len(warnings), 3*lineStreamDepth)
	}
	for i, m := range warnings {
		if m != fmt.Sprint(i) {
			t.Fatalf("warning %d is %q: order lost", i, m)
		}
	}
	if progress > lineStreamDepth+2 {
		t.Errorf("%d progress lines kept: the queue is not bounded", progress)
	}
	n := len(lines)
	if !strings.Contains(lines[n-3], `"final":true`) || !strings.Contains(lines[n-2], `"type":"target"`) || !strings.Contains(lines[n-1], `"type":"summary"`) {
		t.Errorf("tail = %q", lines[n-3:])
	}
}

// An interrupted run keeps the guarantees: the running target gets its final
// progress, skipped targets get no start, and the summary is last.
func TestScrapeProgress_interruptOrdering(t *testing.T) {
	dir := t.TempDir()
	pkgbBlockSc.emitted = make(chan struct{})
	o, sink := pkgbOpts(t, dir, pkgbFast+"po1", pkgbBlock, pkgbFast+"po2")
	o.progress = true
	o.now = fakeClock(time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-pkgbBlockSc.emitted
		cancel()
	}()
	_, err := scrapeCore(ctx, pkgbCfg(), o)
	if exitCodeOf(err) != ExitInterrupted {
		t.Fatalf("err = %v", err)
	}
	var b strings.Builder
	var kinds []string
	for _, e := range sink.ev {
		line, err := encodeScrapeLine(e.typ, e.ok, e.result, e.je)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		k := e.typ
		switch r := e.result.(type) {
		case scrapeTargetResult:
			k += "/" + r.Status
		case scrapeProgressResult:
			if r.Final {
				k += "/final"
			}
		}
		if k == lineWarning {
			continue
		}
		if len(kinds) == 0 || kinds[len(kinds)-1] != k || k != lineProgress {
			kinds = append(kinds, k)
		}
	}
	checkStreamOrder(t, b.String())
	want := "[start progress progress/final target/saved start progress progress/final target/interrupted target/skipped summary]"
	if fmt.Sprint(kinds) != want {
		t.Errorf("events = %v\nwant     %s", kinds, want)
	}
}

type errWriter struct{ err error }

func (w errWriter) Write([]byte) (int, error) { return 0, w.err }

func TestLineStream_onlyAClosedPipeIsTheReaderLeaving(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		failed bool
	}{
		{"closed pipe", fmt.Errorf("write: %w", io.ErrClosedPipe), false},
		{"epipe", &os.PathError{Op: "write", Path: "stdout", Err: syscall.EPIPE}, false},
		{"disk full", errors.New("no space left on device"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var cancelled atomic.Int32
			ls := newLineStream(errWriter{tc.err}, func() { cancelled.Add(1) })
			ls.emit(lineWarning, true, scrapeWarningResult{Level: levelWarn, Code: "w", Message: "m"}, nil)
			ls.close()
			if cancelled.Load() != 1 {
				t.Errorf("run not stopped: %d", cancelled.Load())
			}
			if got := ls.failure() != nil; got != tc.failed {
				t.Errorf("failure() = %v, want error=%v", ls.failure(), tc.failed)
			}
		})
	}
}
