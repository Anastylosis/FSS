package fssrunner

import (
	"context"
	"errors"
	"os"
	"runtime"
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

func TestScrapeLineTypes(t *testing.T) {
	r := stubRunner(t)
	s := startStub(context.Background(), t, r, "stub://lines", ScrapeOptions{})
	evs := drain(s)
	want := []EventType{EventStart, EventTotal, EventProgress, EventWarning, EventUnknown, EventUnknown, EventTarget, EventSummary}
	if len(evs) != len(want) {
		t.Fatalf("got %d events, want %d", len(evs), len(want))
	}
	for i, ev := range evs {
		if ev.Type != want[i] {
			t.Errorf("event %d: type %q, want %q", i, ev.Type, want[i])
		}
	}
	if evs[0].Start.Mode != "full" || evs[1].Total.Total != 40 || evs[2].Progress.Scenes != 20 || evs[3].Warning.Message != "slow down" {
		t.Errorf("payloads: %+v %+v %+v %+v", evs[0].Start, evs[1].Total, evs[2].Progress, evs[3].Warning)
	}
	if evs[4].LineType != "heartbeat" || evs[4].DecodeError != "" {
		t.Errorf("unknown type: %+v", evs[4])
	}
	if evs[5].DecodeError == "" {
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
		Progress: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	evs := drain(s)
	got := evs[0].Warning.Message
	want := "scrape --format=json --progress --full --db -- stub://args https://b.example.com"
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
