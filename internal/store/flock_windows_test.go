//go:build windows

package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLockFileBlocksConcurrent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")

	lock1, err := lockFile(path)
	if err != nil {
		t.Fatalf("first lockFile: %v", err)
	}

	acquired := make(chan struct{})
	go func() {
		lock2, err := lockFile(path)
		if err != nil {
			t.Errorf("second lockFile: %v", err)
			return
		}
		close(acquired)
		_ = lock2.Close()
	}()

	select {
	case <-acquired:
		t.Fatal("second lock acquired while first still held")
	case <-time.After(200 * time.Millisecond):
	}

	_ = lock1.Close()

	select {
	case <-acquired:
	case <-time.After(2 * time.Second):
		t.Fatal("second lock not acquired after first released")
	}
}

func TestLockFileDifferentPathsIndependent(t *testing.T) {
	dir := t.TempDir()

	lock1, err := lockFile(filepath.Join(dir, "a.lock"))
	if err != nil {
		t.Fatalf("lock a: %v", err)
	}
	defer func() { _ = lock1.Close() }()

	lock2, err := lockFile(filepath.Join(dir, "b.lock"))
	if err != nil {
		t.Fatalf("lock b (should not block): %v", err)
	}
	_ = lock2.Close()
}

func TestLockFileReacquireAfterRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "test.lock")

	lock1, err := lockFile(path)
	if err != nil {
		t.Fatalf("first lock: %v", err)
	}
	_ = lock1.Close()

	lock2, err := lockFile(path)
	if err != nil {
		t.Fatalf("second lock after release: %v", err)
	}
	_ = lock2.Close()
}

func TestStoreLockContextCancelWhileWaiting(t *testing.T) {
	origAfter, origPoll := lockNoticeAfter, lockPollInterval
	lockNoticeAfter, lockPollInterval = time.Hour, 5*time.Millisecond
	t.Cleanup(func() { lockNoticeAfter, lockPollInterval = origAfter, origPoll })

	key := KeyFor("https://example.com/studio")
	check := func(t *testing.T, hold func() (interface{ Close() error }, error), wait func(context.Context) error) {
		held, err := hold()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = held.Close() }()
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- wait(ctx) }()
		time.Sleep(150 * time.Millisecond)
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("wait error = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("lock wait ignored cancellation")
		}
	}

	t.Run("flat", func(t *testing.T) {
		dir := t.TempDir()
		other := NewFlat(dir, nil) // a second handle stands in for another process
		f := NewFlat(dir, nil)
		check(t,
			func() (interface{ Close() error }, error) { return other.Lock(key) },
			func(ctx context.Context) error {
				_, err := f.LockContext(ctx, key)
				return err
			})
	})
	t.Run("sqlite", func(t *testing.T) {
		s, err := NewSQLite(filepath.Join(t.TempDir(), "lock.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		check(t,
			func() (interface{ Close() error }, error) { return s.Lock(key) },
			func(ctx context.Context) error {
				_, err := s.LockContext(ctx, key)
				return err
			})
	})
}

func TestFlatDoubleCloseKeepsNewerHolderWindows(t *testing.T) {
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	foreign := NewFlat(dir, nil)
	first, err := f.Lock(KeyFor(flatTestURL))
	if err != nil {
		t.Fatal(err)
	}
	_ = first.Close()
	second, err := f.Lock(KeyFor(flatTestURL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = second.Close() }()
	_ = first.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	if c, err := foreign.LockContext(ctx, KeyFor(flatTestURL)); err == nil {
		_ = c.Close()
		t.Fatal("a stale second Close released the newer holder's lock")
	}
}
