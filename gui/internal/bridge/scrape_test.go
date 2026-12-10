package bridge

import (
	"errors"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func waitFinished(t *testing.T, h *harness) ScrapeFinished {
	t.Helper()
	select {
	case f := <-h.finished:
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("no finished event")
		return ScrapeFinished{}
	}
}

func TestScrapeEventsEndWithFinished(t *testing.T) {
	run := newFakeRun()
	h := newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return run, nil }})
	id, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x"}})
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	run.events <- fssrunner.Event{Type: fssrunner.EventTarget, Target: &fssrunner.TargetResult{URL: "https://x", Status: "saved"}}
	run.events <- fssrunner.Event{Type: fssrunner.EventSummary, Summary: &fssrunner.Summary{Targets: 1, Saved: 1}}
	close(run.events)
	run.res = fssrunner.ScrapeResult{Outcome: fssrunner.OutcomeSuccess, Summary: &fssrunner.Summary{Saved: 1}}
	close(run.done)

	f := waitFinished(t, h)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.events) != 2 || h.events[0].Event.Type != fssrunner.EventTarget || h.events[1].Event.Type != fssrunner.EventSummary {
		t.Fatalf("events = %+v", h.events)
	}
	for i, e := range h.events {
		if e.RunID != id || e.Seq != i+1 {
			t.Errorf("event %d = %s/%d", i, e.RunID, e.Seq)
		}
	}
	if f.RunID != id || f.Seq != 3 || f.Error != nil || f.Result.Outcome != fssrunner.OutcomeSuccess {
		t.Errorf("finished = %+v", f)
	}
	// The slot is free by the time the frontend hears "finished".
	run2 := newFakeRun()
	h.runner.scrape = func() (ScrapeRun, error) { return run2, nil }
	if _, err := h.svc.StartScrape(ScrapeOptions{}); err != nil {
		t.Errorf("second start: %v", err)
	}
	close(run2.events)
	close(run2.done)
	waitFinished(t, h)
}

func TestScrapeFailureIsMapped(t *testing.T) {
	run := newFakeRun()
	h := newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return run, nil }})
	if _, err := h.svc.StartScrape(ScrapeOptions{}); err != nil {
		t.Fatal(err)
	}
	close(run.events)
	run.res = fssrunner.ScrapeResult{ExitCode: 2, Outcome: fssrunner.OutcomeRefused}
	run.err = &fssrunner.CommandError{Code: fssrunner.CodeRefused, Message: "refused"}
	close(run.done)
	f := waitFinished(t, h)
	if f.Error == nil || f.Error.Kind != KindCommand || f.Error.Code != fssrunner.CodeRefused || f.Result.Outcome != fssrunner.OutcomeRefused {
		t.Errorf("finished = %+v", f)
	}
}

func TestScrapeBusyAndStop(t *testing.T) {
	run := newFakeRun()
	h := newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return run, nil }})
	if _, err := h.svc.StartScrape(ScrapeOptions{}); err != nil {
		t.Fatal(err)
	}
	_, err := h.svc.StartScrape(ScrapeOptions{})
	var be *BridgeError
	if !errors.As(err, &be) || be.Kind != KindBusy {
		t.Fatalf("second start = %#v", err)
	}
	if _, err := h.svc.SetFssPath(t.Context(), "/x"); !errors.As(err, &be) || be.Kind != KindBusy {
		t.Errorf("SetFssPath during a run = %#v", err)
	}
	h.svc.StopScrape()
	if run.stops != 1 {
		t.Errorf("stops = %d", run.stops)
	}
	close(run.events)
	close(run.done)
	waitFinished(t, h)
	h.svc.StopScrape() // idle: no-op
	if run.stops != 1 {
		t.Errorf("idle stop reached the run")
	}
}

func TestRunnerBusyIsSurfaced(t *testing.T) {
	h := newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return nil, fssrunner.ErrBusy }})
	_, err := h.svc.StartScrape(ScrapeOptions{})
	var be *BridgeError
	if !errors.As(err, &be) || be.Kind != KindBusy {
		t.Fatalf("got %#v", err)
	}
	// A failed start must not leave the service stuck.
	if h.svc.run != nil {
		t.Error("run left set")
	}
}

func TestStartScrapePassesFlagsOnlyWhenFssHasThem(t *testing.T) {
	for _, c := range []struct {
		name   string
		runner *fakeRunner
		want   bool
	}{
		{"new fss", &fakeRunner{}, true},
		{"fss without --progress", &fakeRunner{noProgress: true}, false},
		{"old fss", &fakeRunner{oldFss: true, noProgress: true}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := newFakeRun()
			c.runner.scrape = func() (ScrapeRun, error) { return run, nil }
			h := newHarness(t, c.runner)
			if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x"}}); err != nil {
				t.Fatal(err)
			}
			close(run.events)
			close(run.done)
			waitFinished(t, h)
			if len(c.runner.started) != 1 {
				t.Fatalf("started = %+v", c.runner.started)
			}
			o := c.runner.started[0]
			if o.Progress != c.want || o.CancelOnStdinEOF != c.want {
				t.Fatalf("options = %+v, want both %v", o, c.want)
			}
		})
	}
}

func TestStartScrapeRejectsATargetWithANewline(t *testing.T) {
	h := newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return newFakeRun(), nil }})
	for _, target := range []string{"https://a.example/x\nhttps://b.example/y", "https://a.example/x\r", "\nhttps://a.example/x"} {
		_, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://ok.example/", target}})
		if be := MapError(err); be == nil || be.Code != "invalid_target" {
			t.Errorf("%q: %v", target, err)
		}
	}
	if len(h.runner.started) != 0 {
		t.Fatal("a target with a newline reached the runner")
	}
}
