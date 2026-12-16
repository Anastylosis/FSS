package scraper

import (
	"context"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func recvWithin(t *testing.T, ch <-chan SceneResult) (SceneResult, bool) {
	t.Helper()
	select {
	case r, ok := <-ch:
		return r, ok
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting on channel")
		return SceneResult{}, false
	}
}

func TestGo_panicBecomesError(t *testing.T) {
	out := make(chan SceneResult)
	Go(context.Background(), out, func() { panic("boom") })

	r, ok := recvWithin(t, out)
	if !ok || r.Kind != KindError {
		t.Fatalf("got %+v ok=%v, want one error result", r, ok)
	}
	if !strings.Contains(r.Err.Error(), "boom") {
		t.Errorf("error %q lacks panic value", r.Err)
	}
	if k := Classify(r.Err); k != FailureUnknown || !k.MissingData() {
		t.Errorf("kind = %v, want unknown", k)
	}
	if _, ok := recvWithin(t, out); ok {
		t.Error("channel not closed after the error")
	}
}

func TestGo_panicWithErrorValueStaysUnknown(t *testing.T) {
	out := make(chan SceneResult)
	Go(context.Background(), out, func() { panic(context.Canceled) })
	r, _ := recvWithin(t, out)
	if k := Classify(r.Err); k != FailureUnknown {
		t.Errorf("kind = %v, want unknown", k)
	}
}

func TestGo_panicAfterCancelDoesNotLeak(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	out := make(chan SceneResult) // nobody reads
	cancel()
	before := runtime.NumGoroutine()
	Go(ctx, out, func() { panic("late") })

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before {
		if time.Now().After(deadline) {
			t.Fatal("goroutine still alive: send ignored ctx")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, ok := <-out; ok {
		t.Fatal("channel not closed")
	}
}

func TestGo_normalReturnClosesWithoutResult(t *testing.T) {
	out := make(chan SceneResult)
	Go(context.Background(), out, func() {})
	if r, ok := recvWithin(t, out); ok {
		t.Fatalf("unexpected result %+v", r)
	}
}

func TestGo_goexitClosesChannel(t *testing.T) {
	out := make(chan SceneResult)
	Go(context.Background(), out, func() { runtime.Goexit() })
	if r, ok := recvWithin(t, out); ok {
		t.Fatalf("unexpected result %+v", r)
	}
}

func TestPaginate_callbackPanicBecomesError(t *testing.T) {
	out := make(chan SceneResult, 10)
	Paginate(context.Background(), ListOpts{}, "test", out,
		func(_ context.Context, page int) (PageResult, error) {
			if page == 2 {
				panic("bad page")
			}
			return PageResult{Scenes: []models.Scene{scene("a")}}, nil
		})
	close(out)

	var errs []SceneResult
	scenes := 0
	for _, r := range collectResults(out) {
		switch r.Kind {
		case KindError:
			errs = append(errs, r)
		case KindScene:
			scenes++
		}
	}
	if scenes != 1 || len(errs) != 1 {
		t.Fatalf("scenes=%d errors=%d, want 1 and 1", scenes, len(errs))
	}
	if msg := errs[0].Err.Error(); !strings.Contains(msg, "page 2") || !strings.Contains(msg, "bad page") {
		t.Errorf("error %q", msg)
	}
}
