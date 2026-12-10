package fssrunner

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func startStub(ctx context.Context, t *testing.T, r *Runner, target string, o ScrapeOptions) *Scrape {
	t.Helper()
	o.Targets = []string{target}
	s, err := r.StartScrape(ctx, o)
	if err != nil {
		t.Fatalf("StartScrape(%s): %v", target, err)
	}
	return s
}

func drain(s *Scrape) []Event {
	var evs []Event
	for ev := range s.Events() {
		evs = append(evs, ev)
	}
	return evs
}

func TestScrapeStreamsThenStopsOnStdinClose(t *testing.T) {
	before := runtime.NumGoroutine()
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://stream", ScrapeOptions{CancelOnStdinEOF: true, Grace: time.Minute})

	// The stub is blocked on stdin, so this line can only arrive by streaming.
	first := <-s.Events()
	if first.Type != EventTarget || first.Target == nil || first.Target.URL != "https://example.com/a" {
		t.Fatalf("first event = %+v", first)
	}
	s.Stop()
	rest := drain(s)
	if len(rest) != 1 || rest[0].Type != EventSummary || !rest[0].Summary.Interrupted {
		t.Fatalf("rest = %+v", rest)
	}
	res, err := s.Wait()
	if res.ExitCode != 3 || res.Outcome != OutcomeInterrupted || !res.Stopped || res.Killed {
		t.Fatalf("result = %+v", res)
	}
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Code != CodeInterrupted {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(strings.Join(s.Args(), " "), "--cancel-on-stdin-eof") {
		t.Fatalf("args = %v", s.Args())
	}
	assertPipesClosed(t, s)
	waitGoroutines(t, before)
}

func assertPipesClosed(t *testing.T, s *Scrape) {
	t.Helper()
	if _, err := s.stdout.Read(make([]byte, 1)); !errors.Is(err, os.ErrClosed) {
		t.Errorf("stdout read after Wait: %v", err)
	}
	if _, err := s.stdin.Write([]byte("x")); err == nil {
		t.Error("stdin still writable after Wait")
	}
}

func TestScrapeKilledAfterGrace(t *testing.T) {
	before := runtime.NumGoroutine()
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://ignore", ScrapeOptions{Grace: 100 * time.Millisecond})
	<-s.Events() // printed after the stub ignores signals
	s.Stop()
	drain(s)
	res, err := s.Wait()
	if !res.Killed || res.Outcome != OutcomeKilled || !res.Stopped {
		t.Fatalf("result = %+v", res)
	}
	var pe *ProcessError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v", err)
	}
	assertPipesClosed(t, s)
	waitGoroutines(t, before)
}

func TestScrapeLongLine(t *testing.T) {
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://big", ScrapeOptions{})
	evs := drain(s)
	if len(evs) != 2 || evs[0].Target == nil || len(evs[0].Target.URL) != 2<<20 {
		t.Fatalf("got %d events; first type %v", len(evs), evs[0].Type)
	}
	res, err := s.Wait()
	if err != nil || res.Outcome != OutcomeSuccess || res.Summary == nil || res.Summary.Saved != 1 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestScrapeOverlongLineIsSkippedWithAnError(t *testing.T) {
	old := maxLineBytes
	maxLineBytes = 1 << 20
	t.Cleanup(func() { maxLineBytes = old })
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://big", ScrapeOptions{})
	evs := drain(s)
	if len(evs) != 2 || evs[0].Type != EventUnknown || evs[0].Error == nil || evs[0].Error.Code != ErrLineTooLong || evs[0].DecodeError == "" || evs[1].Summary == nil {
		t.Fatalf("events: %+v", evs)
	}
	res, err := s.Wait()
	if err != nil || res.Summary == nil || res.Summary.Saved != 1 {
		t.Fatalf("the stream after the long line was lost: %+v %v", res, err)
	}
}

func TestReadLineKeepsAtMostTheLimit(t *testing.T) {
	br := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 300)+"\nshort\n"), 16)
	if line, tooLong, err := readLine(br, 100); !tooLong || line != nil || err != nil {
		t.Fatalf("%d %v %v", len(line), tooLong, err)
	}
	if line, tooLong, err := readLine(br, 100); tooLong || string(line) != "short\n" || err != nil {
		t.Fatalf("%q %v %v", line, tooLong, err)
	}
}

func TestScrapeLineTypes(t *testing.T) {
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://lines", ScrapeOptions{})
	evs := drain(s)
	want := []EventType{EventStart, EventTotal, EventProgress, EventProgress, EventWarning, EventUnknown, EventUnknown, EventTarget, EventSummary}
	if len(evs) != len(want) {
		t.Fatalf("got %d events, want %d", len(evs), len(want))
	}
	for i, ev := range evs {
		if ev.Type != want[i] {
			t.Errorf("event %d: type %q, want %q", i, ev.Type, want[i])
		}
	}
	wantStart := StartInfo{URL: "https://example.com/a", SiteID: "ex", Creator: "Jo", Mode: "full", Index: 2, Count: 3}
	if *evs[0].Start != wantStart || evs[1].Total.Total != 40 {
		t.Errorf("start/total: %+v %+v", evs[0].Start, evs[1].Total)
	}
	if p := evs[2].Progress; p.Scenes != 20 || p.Total != 40 || p.Final {
		t.Errorf("progress: %+v", p)
	}
	if p := evs[3].Progress; p.Scenes != 30 || !p.Final {
		t.Errorf("final progress: %+v", p)
	}
	if w := evs[4].Warning; w.Level != "warn" || w.Code != "fetch_error" || w.Message != "slow down" {
		t.Errorf("warning: %+v", w)
	}
	if evs[5].LineType != "heartbeat" || evs[5].DecodeError != "" {
		t.Errorf("unknown type: %+v", evs[5])
	}
	if evs[6].DecodeError == "" {
		t.Errorf("garbage line has no DecodeError")
	}
	if _, err := s.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestScrapeRefusedExit(t *testing.T) {
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://refused", ScrapeOptions{})
	evs := drain(s)
	if evs[0].Target.Status != StatusRefused || evs[0].Target.RefusalReason != RefusalZeroScenes || evs[0].OK {
		t.Fatalf("target = %+v", evs[0])
	}
	res, err := s.Wait()
	var ce *CommandError
	if res.Outcome != OutcomeRefused || !errors.As(err, &ce) || ce.Reason != RefusalZeroScenes || ce.ExitCode != 2 {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestScrapeFailureWithoutSummary(t *testing.T) {
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://nosummary", ScrapeOptions{})
	res, err := s.Wait()
	var pe *ProcessError
	if res.ExitCode != 1 || !errors.As(err, &pe) || !strings.Contains(res.Stderr, "Error: crashed") {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

func TestScrapeWaitWithoutReadingEvents(t *testing.T) {
	before := runtime.NumGoroutine()
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://lines", ScrapeOptions{})
	res, err := s.Wait()
	if err != nil || res.Summary == nil {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	for range s.Events() {
	}
	waitGoroutines(t, before)
}

func TestScrapeOneAtATime(t *testing.T) {
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://stream", ScrapeOptions{})
	<-s.Events()
	if _, err := r.StartScrape(context.Background(), ScrapeOptions{Targets: []string{"stub://big"}}); !errors.Is(err, ErrBusy) {
		t.Fatalf("second scrape: %v", err)
	}
	if h, err := r.Handshake(context.Background()); err != nil || h.Version != "v9.9.9" {
		t.Fatalf("one-shot during a scrape: %+v %v", h, err)
	}
	s.Stop()
	drain(s)
	_, _ = s.Wait()
	s2 := startStub(context.Background(), t, r, "stub://big", ScrapeOptions{})
	drain(s2)
	if _, err := s2.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestScrapeContextCancel(t *testing.T) {
	before := runtime.NumGoroutine()
	r := stubRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := startStub(ctx, t, r, "stub://stream", ScrapeOptions{})
	<-s.Events()
	cancel()
	drain(s)
	res, _ := s.Wait()
	if !res.Stopped || res.Killed || res.Outcome != OutcomeInterrupted {
		t.Fatalf("result = %+v", res)
	}

	ctx, cancel = context.WithCancel(context.Background())
	s = startStub(ctx, t, r, "stub://ignore", ScrapeOptions{Grace: 50 * time.Millisecond})
	<-s.Events()
	cancel()
	drain(s)
	if res, _ := s.Wait(); !res.Killed {
		t.Fatalf("result = %+v", res)
	}
	waitGoroutines(t, before)
}

func TestScrapeArgs(t *testing.T) {
	r := stubRunner(t)
	s, err := r.StartScrape(context.Background(), ScrapeOptions{
		Targets:  []string{"stub://args", "https://b.example.com"},
		Flags:    []string{"--full", "--db"},
		Progress: true, CancelOnStdinEOF: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	evs := drain(s)
	got := evs[0].Warning.Message
	want := "scrape --format=json --progress --cancel-on-stdin-eof --full --db -- stub://args https://b.example.com"
	if got != want {
		t.Fatalf("args\n got %q\nwant %q", got, want)
	}
	if _, err := s.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestScrapeCanceledContextDoesNotStart(t *testing.T) {
	r := stubRunner(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.StartScrape(ctx, ScrapeOptions{Targets: []string{"stub://big"}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func manyTargets(first string, n int) []string {
	out := []string{first}
	for i := 1; i < n; i++ {
		out = append(out, fmt.Sprintf("https://studio%d.example/videos", i))
	}
	return out
}

// A list too long for a command line goes through a private temp file that is
// gone once the run ends.
func TestScrapeLongTargetListUsesAFile(t *testing.T) {
	r := stubRunner(t)
	r.CommandLineLimit = 2000
	s, err := r.StartScrape(context.Background(), ScrapeOptions{Targets: manyTargets("stub://lines", 300)})
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.Wait()
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(s.Args(), "--") || !strings.Contains(res.Stderr, "COUNT=300") {
		t.Fatalf("args %q stderr %q", s.Args(), res.Stderr)
	}
	m := regexp.MustCompile(`TARGETSFILE=(\S+) MODE=(\d+)`).FindStringSubmatch(res.Stderr)
	if m == nil {
		t.Fatalf("no file reported: %q", res.Stderr)
	}
	if runtime.GOOS != "windows" && m[2] != "600" {
		t.Errorf("mode %s", m[2])
	}
	if _, err := os.Stat(m[1]); !os.IsNotExist(err) {
		t.Errorf("%s still exists", m[1])
	}

	short, err := r.StartScrape(context.Background(), ScrapeOptions{Targets: []string{"stub://lines"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := short.Wait(); err != nil || !slices.Contains(short.Args(), "--") {
		t.Fatalf("a short list stays on the command line: %q %v", short.Args(), err)
	}
}

func TestScrapeTargetsFileRemovedOnKill(t *testing.T) {
	r := stubRunner(t)
	r.CommandLineLimit = 2000
	before := listTargetFiles(t)
	s, err := r.StartScrape(context.Background(), ScrapeOptions{Targets: manyTargets("stub://ignore", 300), Grace: 50 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if after := listTargetFiles(t); len(after) != len(before)+1 {
		t.Fatalf("expected one new targets file, got %v", after)
	}
	<-s.Events()
	s.Stop()
	res, _ := s.Wait()
	if !res.Killed {
		t.Fatalf("%+v", res)
	}
	if after := listTargetFiles(t); len(after) != len(before) {
		t.Fatalf("targets file left behind after a kill: %v", after)
	}
}

func TestScrapeTooLongForAnOldFss(t *testing.T) {
	r := stubRunner(t)
	r.CommandLineLimit = 2000
	r.Env = append(r.Env, "FSSRUNNER_STUB_OLD=1")
	// A fresh path, so the capability cache does not answer for the new stub.
	link := filepath.Join(t.TempDir(), "fss-old"+filepath.Ext(r.Path))
	if err := os.Link(r.Path, link); err != nil {
		t.Skip("cannot link the test binary:", err)
	}
	r.Path = link
	_, err := r.StartScrape(context.Background(), ScrapeOptions{Targets: manyTargets("stub://lines", 300)})
	if !errors.Is(err, ErrCommandLineTooLong) {
		t.Fatalf("err = %v", err)
	}
	s, err := r.StartScrape(context.Background(), ScrapeOptions{Targets: manyTargets("stub://lines", 3)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestCapabilities(t *testing.T) {
	caps, err := stubRunner(t).Capabilities(context.Background())
	if err != nil || !caps.ConfigEdit || !caps.TargetsFrom || !caps.Progress || !caps.StdinCancel || !caps.Forget {
		t.Fatalf("%+v %v", caps, err)
	}
}

func TestCapabilitiesOldFss(t *testing.T) {
	r := stubRunner(t)
	r.Env = append(r.Env, "FSSRUNNER_STUB_OLD=1")
	link := filepath.Join(t.TempDir(), "fss-old"+filepath.Ext(r.Path))
	if err := os.Link(r.Path, link); err != nil {
		t.Skip("cannot link the test binary:", err)
	}
	r.Path = link
	caps, err := r.Capabilities(context.Background())
	if err != nil || caps != (Capabilities{}) {
		t.Fatalf("%+v %v", caps, err)
	}
}

func TestCapsFromHelp(t *testing.T) {
	cfg := []byte("Available Commands:\n  get         Print settings\n")
	cases := []struct {
		name, scrape string
		progress     bool
	}{
		{"flag line", "Flags:\n      --progress   with --format json, also stream lines\n", true},
		{"as printed by fss", "Flags:\n      --progress[=true|false]       with --format json, also stream lines\n", true},
		{"short form", "Flags:\n  -p, --progress   x\n", true},
		{"flag at end of help", "Flags:\n      --progress", true},
		{"only in prose", "Flags:\n      --format string   use --progress for live lines\n", false},
		{"longer flag name", "Flags:\n      --progress-bar   x\n", false},
		{"older fss", "Flags:\n      --targets-from string   x\n", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := capsFromHelp(cfg, []byte(c.scrape))
			if got.Progress != c.progress || got.StdinCancel != c.progress || !got.ConfigEdit {
				t.Fatalf("%+v", got)
			}
		})
	}
}

func listTargetFiles(t *testing.T) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(os.TempDir(), "fss-targets-*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}
