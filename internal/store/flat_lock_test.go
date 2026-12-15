package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Pins Flat.Lock's re-entrancy contract against the OS lock itself, not the
// held map: one Flat re-enters, any other handle in the same process waits
// like another process would, and only the last close lets it in.
func TestFlatLockReentrancyIsPerFlatValue(t *testing.T) {
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	other := NewFlat(dir, nil)
	spelling := "http://WWW.Example.com/videos/"
	if KeyFor(spelling) != KeyFor(flatTestURL) {
		t.Fatalf("test setup: %q and %q are not one studio", spelling, flatTestURL)
	}

	otherCannotLock := func(stage string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		c, err := other.LockContext(ctx, KeyFor(flatTestURL))
		if err == nil {
			_ = c.Close()
			t.Fatalf("%s: a second Flat in the same process took a held lock", stage)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%s: second Flat got %v, want it to wait until its deadline", stage, err)
		}
	}

	outer, err := f.Lock(KeyFor(flatTestURL))
	if err != nil {
		t.Fatal(err)
	}
	// Another spelling of the same studio, from another goroutine, re-enters.
	got := make(chan error, 1)
	var inner interface{ Close() error }
	go func() {
		c, err := f.Lock(KeyFor(spelling))
		inner = c
		got <- err
	}()
	select {
	case err := <-got:
		if err != nil {
			t.Fatalf("re-entrant Lock: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("re-entrant Lock on the same Flat blocked")
	}
	if n := len(f.held); n != 1 {
		t.Fatalf("two spellings of one studio tracked as %d locks, want 1", n)
	}

	otherCannotLock("both held")
	if err := inner.Close(); err != nil {
		t.Fatal(err)
	}
	otherCannotLock("inner closed")
	if err := inner.Close(); err != nil {
		t.Fatal(err)
	}
	otherCannotLock("inner closed twice")

	if err := outer.Close(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, err := other.LockContext(ctx, KeyFor(flatTestURL))
	if err != nil {
		t.Fatalf("second Flat after the last Close: %v", err)
	}
	_ = c.Close()
}
