package bridge

import (
	"sync/atomic"
	"testing"
	"time"
)

func busyGuard(t *testing.T, confirm func(Activity) bool) (*CloseGuard, *atomic.Int32, *atomic.Bool) {
	t.Helper()
	run := newFakeRun()
	h := newHarness(t, &fakeRunner{scrape: func() (ScrapeRun, error) { return run, nil }})
	if _, err := h.svc.StartScrape(ScrapeOptions{Targets: []string{"https://x"}}); err != nil {
		t.Fatal(err)
	}
	var emitted atomic.Int32
	var quit atomic.Bool
	h.svc.quit = func() { quit.Store(true) }
	return &CloseGuard{
		Svc:     h.svc,
		Emit:    func(Activity) { emitted.Add(1) },
		Confirm: confirm,
		Timeout: 30 * time.Millisecond,
	}, &emitted, &quit
}

func waitFor(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 200; i++ {
		if f() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out: %s", what)
}

func TestCloseGuardIdleAllowsClose(t *testing.T) {
	h := newHarness(t, &fakeRunner{})
	g := &CloseGuard{Svc: h.svc, Emit: func(Activity) { t.Error("emitted while idle") }, Timeout: time.Millisecond}
	if !g.Attempt() {
		t.Fatal("idle close was blocked")
	}
}

func TestCloseGuardDeadFrontendFallsBackToNativeYes(t *testing.T) {
	asked := make(chan Activity, 1)
	g, emitted, quit := busyGuard(t, func(a Activity) bool { asked <- a; return true })
	if g.Attempt() {
		t.Fatal("busy close was allowed")
	}
	if emitted.Load() != 1 {
		t.Fatalf("emitted %d", emitted.Load())
	}
	if a := <-asked; !a.Scraping {
		t.Errorf("native dialog got %+v", a)
	}
	waitFor(t, "quit", quit.Load)
	if !g.Attempt() {
		t.Error("close still blocked after the native yes")
	}
}

func TestCloseGuardNativeNoKeepsWindow(t *testing.T) {
	asked := make(chan struct{}, 1)
	g, _, quit := busyGuard(t, func(Activity) bool { asked <- struct{}{}; return false })
	g.Attempt()
	<-asked
	time.Sleep(20 * time.Millisecond)
	if quit.Load() || g.Attempt() {
		t.Error("window closed after the native no")
	}
}

func TestCloseGuardAnsweringFrontendSuppressesNativeDialog(t *testing.T) {
	g, _, quit := busyGuard(t, func(Activity) bool { t.Error("native dialog shown"); return true })
	g.Attempt()
	g.Seen()
	time.Sleep(100 * time.Millisecond)
	if quit.Load() {
		t.Error("quit without the user's yes")
	}
}
