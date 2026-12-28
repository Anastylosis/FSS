package store

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const lockTestURL = "https://example.com/studio"

func fastLockPoll(t *testing.T) {
	t.Helper()
	orig, origOut := lockPollInterval, lockNoticeOut
	lockPollInterval, lockNoticeOut = 2*time.Millisecond, io.Discard
	t.Cleanup(func() { lockPollInterval, lockNoticeOut = orig, origOut })
}

func TestStudioLockFileGoesAwayOnRelease(t *testing.T) {
	dir := t.TempDir()
	path := studioLockPath(dir, lockTestURL)
	if filepath.Dir(path) != filepath.Join(dir, LocksDirName) {
		t.Fatalf("lock path %s is not under %s", path, LocksDirName)
	}
	l, err := lockStudioFile(context.Background(), dir, lockTestURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no lock file while held: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("lock file still there after release: %v", err)
	}
	if err := l.Close(); err != nil {
		t.Errorf("second Close: %v", err)
	}
}

// A process killed while holding the lock leaves its file; the next holder
// takes it over and removes it.
func TestStudioLockLeftoverIsTakenOverAndRemoved(t *testing.T) {
	dir := t.TempDir()
	path := studioLockPath(dir, lockTestURL)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l, err := lockStudioFile(context.Background(), dir, lockTestURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = l.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("leftover not removed: %v", err)
	}
}

// holdExclusive takes the lock, checks nobody else is inside, and stays a
// moment so an overlapping holder would be seen.
func holdExclusive(t *testing.T, dir string, inside *atomic.Int32, stay time.Duration) {
	t.Helper()
	l, err := lockStudioFile(context.Background(), dir, lockTestURL)
	if err != nil {
		t.Error(err)
		return
	}
	if n := inside.Add(1); n != 1 {
		t.Errorf("%d holders at once", n)
	}
	time.Sleep(stay)
	inside.Add(-1)
	if err := l.Close(); err != nil {
		t.Error(err)
	}
}

// B opens the file and waits while A holds it. A deletes it on release; C
// arrives after the delete and creates a fresh one. B's lock on the deleted
// file must not let it in beside C.
func TestStudioLockWaiterOnDeletedFileDoesNotJoinNewHolder(t *testing.T) {
	fastLockPoll(t)
	dir := t.TempDir()
	var inside atomic.Int32

	a, err := lockStudioFile(context.Background(), dir, lockTestURL)
	if err != nil {
		t.Fatal(err)
	}
	inside.Add(1)

	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); holdExclusive(t, dir, &inside, 50*time.Millisecond) }()
	time.Sleep(30 * time.Millisecond) // B has opened the file and is polling

	inside.Add(-1)
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Add(1)
	go func() { defer wg.Done(); holdExclusive(t, dir, &inside, 50*time.Millisecond) }()
	wg.Wait()

	if _, err := os.Stat(studioLockPath(dir, lockTestURL)); !os.IsNotExist(err) {
		t.Errorf("lock file left behind: %v", err)
	}
}

func TestStudioLockStress(t *testing.T) {
	fastLockPoll(t)
	dir := t.TempDir()
	var inside atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 25 {
				holdExclusive(t, dir, &inside, 0)
			}
		}()
	}
	wg.Wait()
	if _, err := os.Stat(studioLockPath(dir, lockTestURL)); !os.IsNotExist(err) {
		t.Errorf("lock file left behind: %v", err)
	}
}

func TestStudioLockCancelWhileWaiting(t *testing.T) {
	fastLockPoll(t)
	dir := t.TempDir()
	held, err := lockStudioFile(context.Background(), dir, lockTestURL)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if l, err := lockStudioFile(ctx, dir, lockTestURL); err == nil {
		_ = l.Close()
		t.Fatal("got a held lock")
	}
}
