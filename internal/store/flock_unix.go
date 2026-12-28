//go:build !windows

package store

import (
	"errors"
	"os"
	"syscall"
)

func tryLock(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EINTR) {
		return false, nil
	}
	return false, err
}

// lockFileBusy is for Windows: here a file being deleted never refuses an open.
func lockFileBusy(error) bool { return false }

// unlockFile is a no-op: closing the descriptor releases the flock.
func unlockFile(*os.File) error { return nil }

// releaseRemoving deletes the file while the lock is still held, so no other
// process can have taken it in between, then lets go. A waiter that opened
// the file before the delete wins a lock on a file no longer at its path,
// which waitLock detects.
func releaseRemoving(f *os.File, path string) error {
	if same, err := stillAt(f, path); err == nil && same {
		_ = os.Remove(path)
	}
	return f.Close()
}
