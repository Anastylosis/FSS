package bridge

import (
	"context"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func TestActivityNamesWhatRuns(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, &fakeRunner{})
	if a, blocked := h.svc.QuitBlocked(); a.Busy() || blocked {
		t.Fatalf("idle app blocks quitting: %+v", a)
	}

	for _, what := range []string{"remove", "undo"} {
		entered, release := make(chan struct{}), make(chan struct{})
		h = newHarness(t, &fakeRunner{
			forget: func(context.Context, fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
				close(entered)
				<-release
				return fssrunner.ForgetResult{}, nil
			},
			restore: func(string, bool) (fssrunner.ForgetResult, error) {
				close(entered)
				<-release
				return fssrunner.ForgetResult{Restore: &fssrunner.RestoreInfo{}}, nil
			},
		})
		done := make(chan struct{})
		go func() {
			defer close(done)
			if what == "remove" {
				_, _ = h.svc.Remove(ctx, RemoveRequest{URLs: []string{"u"}})
			} else {
				_, _ = h.svc.UndoRemove(ctx, "20261206T101500Z")
			}
		}()
		<-entered
		a, blocked := h.svc.QuitBlocked()
		if !blocked || a.Removing != (what == "remove") || a.Undoing != (what == "undo") {
			t.Errorf("%s: %+v blocked=%v", what, a, blocked)
		}
		close(release)
		<-done
		if _, blocked := h.svc.QuitBlocked(); blocked {
			t.Errorf("%s: still blocked after it finished", what)
		}
	}

	run := newFakeRun()
	h = newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return run, nil }})
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x"}}); err != nil {
		t.Fatal(err)
	}
	if a, blocked := h.svc.QuitBlocked(); !a.Scraping || !blocked {
		t.Errorf("scrape: %+v blocked=%v", a, blocked)
	}
	close(run.events)
	close(run.done)
	waitFinished(t, h)
}

func TestImportAndFssUpdateBlockQuitting(t *testing.T) {
	h, lr := newLibHarness(t, cfgState(true, "default", "/d/fss.db"))
	lr.importWait = make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = h.svc.ImportLibrary(context.Background())
	}()
	deadline := time.After(5 * time.Second)
	for !h.svc.Activity().Importing {
		select {
		case <-deadline:
			t.Fatal("import never showed as running")
		case <-time.After(5 * time.Millisecond):
		}
	}
	if _, blocked := h.svc.QuitBlocked(); !blocked {
		t.Error("import does not block quitting")
	}
	close(lr.importWait)
	<-done

	h.svc.mu.Lock()
	h.svc.updating = true
	h.svc.mu.Unlock()
	if a, blocked := h.svc.QuitBlocked(); !a.UpdatingFss || !blocked {
		t.Errorf("fss update: %+v", a)
	}
}

func TestConfirmQuitClosesOnceAndLiftsTheGuard(t *testing.T) {
	quits := make(chan struct{}, 2)
	h := newHarness(t, &fakeRunner{})
	h.svc.quit = func() { quits <- struct{}{} }
	h.svc.mu.Lock()
	h.svc.importing = true
	h.svc.mu.Unlock()
	if _, blocked := h.svc.QuitBlocked(); !blocked {
		t.Fatal("not blocked")
	}
	h.svc.ConfirmQuit()
	select {
	case <-quits:
	case <-time.After(5 * time.Second):
		t.Fatal("window not closed")
	}
	if _, blocked := h.svc.QuitBlocked(); blocked {
		t.Error("still blocked after the user agreed")
	}
}
