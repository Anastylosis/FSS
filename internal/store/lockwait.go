package store

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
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

// LocksDirName is the folder, inside a store's directory, that holds its
// per-studio lock files. Each exists only while a studio is locked.
const LocksDirName = ".locks"

// studioLockPath is the one place both stores name a studio's lock file, so
// a database and an export folder that share a directory share the file.
func studioLockPath(dir, studioURL string) string {
	return filepath.Join(dir, LocksDirName, Slugify(studioURL)+".lock")
}

// lockStudioFile takes a studio's lock and deletes the file on release.
func lockStudioFile(ctx context.Context, dir, studioURL string) (io.Closer, error) {
	if err := os.MkdirAll(filepath.Join(dir, LocksDirName), 0o700); err != nil {
		return nil, fmt.Errorf("creating lock dir: %w", err)
	}
	path := studioLockPath(dir, studioURL)
	f, err := waitLock(ctx, path, studioURL, true)
	if err != nil {
		return nil, err
	}
	return &fileLock{f: f, path: path, remove: true}, nil
}

// lockFileCtx takes the exclusive lock without ever blocking in the kernel:
// a blocking flock(2) ignores ctx, and Go restarts it after SIGINT, so Ctrl+C
// would do nothing while another process held the lock. It polls a
// non-blocking attempt and says so once the wait passes lockNoticeAfter. The
// file is left in place.
func lockFileCtx(ctx context.Context, path, label string) (io.Closer, error) {
	f, err := waitLock(ctx, path, label, false)
	if err != nil {
		return nil, err
	}
	return &fileLock{f: f}, nil
}

// lockBusyLimit bounds the retries of an open that lockFileBusy excuses, so a
// folder fss may not write to is still reported.
const lockBusyLimit = 3 * time.Second

// waitLock opens path and polls for its lock. With checkPath, a lock won on a
// file that is no longer at path (its holder deleted it on release) is let go
// and the wait starts over on whatever file is there now.
func waitLock(ctx context.Context, path, label string, checkPath bool) (*os.File, error) {
	start := time.Now()
	noticed := false
	var busySince time.Time
	for {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
		if err != nil {
			if busySince.IsZero() {
				busySince = time.Now()
			}
			if !checkPath || !lockFileBusy(err) || time.Since(busySince) >= lockBusyLimit {
				return nil, fmt.Errorf("opening lock file %s: %w", path, err)
			}
			select {
			case <-ctx.Done():
				return nil, fmt.Errorf("waiting for lock %s: %w", path, ctx.Err())
			case <-time.After(lockPollInterval):
			}
			continue
		}
		busySince = time.Time{}
		for {
			held, err := tryLock(f)
			if err != nil {
				_ = f.Close()
				return nil, fmt.Errorf("acquiring lock %s: %w", path, err)
			}
			if held {
				if !checkPath {
					return f, nil
				}
				same, err := stillAt(f, path)
				if err != nil {
					_ = unlockFile(f)
					_ = f.Close()
					return nil, fmt.Errorf("checking lock %s: %w", path, err)
				}
				if same {
					return f, nil
				}
				_ = unlockFile(f)
				_ = f.Close()
				break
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
}

// stillAt reports whether the open file is the one at path. A missing path is
// false, not an error: the previous holder deleted it.
func stillAt(f *os.File, path string) (bool, error) {
	held, err := f.Stat()
	if err != nil {
		return false, err
	}
	cur, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(held, cur), nil
}

// fileLock releases once: a stale second Close must not unlock a handle value
// the OS may already have reused for a newer holder. With remove set, release
// also deletes the file (releaseRemoving, per OS); a file that cannot be
// deleted is left for a later holder and is not an error.
type fileLock struct {
	f      *os.File
	path   string
	remove bool
	once   sync.Once
	err    error
}

func (l *fileLock) Close() error {
	l.once.Do(func() {
		if l.remove {
			l.err = releaseRemoving(l.f, l.path)
			return
		}
		l.err = errors.Join(unlockFile(l.f), l.f.Close())
	})
	return l.err
}
