package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

var (
	lockNoticeAfter            = time.Second
	lockPollInterval           = 100 * time.Millisecond
	lockNoticeOut    io.Writer = os.Stderr
)

func announceLockWait(label, path string) {
	if label == "" {
		label = path
	}
	_, _ = fmt.Fprintf(lockNoticeOut, "waiting for lock on %s (held by another fss)\n", label)
}

// LockFile takes the same exclusive process lock as Store.Lock on an
// arbitrary sidecar path, for cmd-layer files that need one.
func LockFile(ctx context.Context, path, label string) (io.Closer, error) {
	return lockFileCtx(ctx, path, label)
}

func lockFile(path string) (io.Closer, error) {
	return lockFileCtx(context.Background(), path, "")
}

// lockFileCtx takes the exclusive lock without ever blocking in the kernel:
// a blocking flock(2) ignores ctx, and Go restarts it after SIGINT, so Ctrl+C
// would do nothing while another process held the lock. It polls a
// non-blocking attempt and says so once the wait passes lockNoticeAfter.
func lockFileCtx(ctx context.Context, path, label string) (io.Closer, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("opening lock file %s: %w", path, err)
	}
	start := time.Now()
	noticed := false
	for {
		held, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("acquiring lock %s: %w", path, err)
		}
		if held {
			return &fileLock{f: f}, nil
		}
		if !noticed && time.Since(start) >= lockNoticeAfter {
			noticed = true
			announceLockWait(label, path)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, fmt.Errorf("waiting for lock %s: %w", path, ctx.Err())
		case <-time.After(lockPollInterval):
		}
	}
}

// fileLock releases once: a stale second Close must not unlock a handle value
// the OS may already have reused for a newer holder.
type fileLock struct {
	f    *os.File
	once sync.Once
	err  error
}

func (l *fileLock) Close() error {
	l.once.Do(func() { l.err = errors.Join(unlockFile(l.f), l.f.Close()) })
	return l.err
}
