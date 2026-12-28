//go:build windows

package store

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

// syscall has no LockFileEx; golang.org/x/sys is only an indirect dependency,
// so the two procs come straight from kernel32 (a KnownDLL, never searched for).
var (
	modkernel32      = syscall.NewLazyDLL("kernel32.dll")
	procLockFileEx   = modkernel32.NewProc("LockFileEx")
	procUnlockFileEx = modkernel32.NewProc("UnlockFileEx")
)

const (
	lockfileFailImmediately = 0x1
	lockfileExclusiveLock   = 0x2

	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33

	// The whole range, as cmd/go's filelock does. A locked range blocks other
	// handles' reads and writes, which is harmless: nothing reads the sidecar.
	lockRangeLow  = ^uint32(0)
	lockRangeHigh = ^uint32(0)
)

// os.OpenFile opens with FILE_SHARE_READ|FILE_SHARE_WRITE, so another process
// can open the sidecar to contend, and non-inheritable, so a child process
// never keeps the lock alive. Without FILE_SHARE_DELETE a held sidecar cannot
// be deleted or renamed. Windows drops the lock when the process dies.
func tryLock(f *os.File) (bool, error) {
	// LockFileEx needs an OVERLAPPED even on a synchronous handle; its zero
	// offset is the start of the range.
	var ol syscall.Overlapped
	r1, _, err := procLockFileEx.Call(f.Fd(),
		lockfileExclusiveLock|lockfileFailImmediately, 0,
		uintptr(lockRangeLow), uintptr(lockRangeHigh), uintptr(unsafe.Pointer(&ol)))
	if r1 != 0 {
		return true, nil
	}
	if errors.Is(err, errorLockViolation) || errors.Is(err, syscall.ERROR_IO_PENDING) {
		return false, nil
	}
	return false, err
}

// lockFileBusy reports whether an open failed because another fss is deleting
// the file at that moment: Windows answers with a sharing violation, or with
// access denied once the delete is pending.
func lockFileBusy(err error) bool {
	return errors.Is(err, errorSharingViolation) || errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}

// unlockFile releases explicitly: Windows releases a lock on close only once
// the system gets round to it, so a waiter could otherwise see it still held.
func unlockFile(f *os.File) error {
	var ol syscall.Overlapped
	r1, _, err := procUnlockFileEx.Call(f.Fd(), 0,
		uintptr(lockRangeLow), uintptr(lockRangeHigh), uintptr(unsafe.Pointer(&ol)))
	if r1 == 0 {
		return err
	}
	return nil
}

// releaseRemoving lets go first, then deletes: Windows refuses to delete a
// file any handle holds open without FILE_SHARE_DELETE, this one's included.
// The same refusal makes the delete safe: while another fss has the file open
// waiting for it, the delete fails and that fss deletes it on its own release.
func releaseRemoving(f *os.File, path string) error {
	err := errors.Join(unlockFile(f), f.Close())
	_ = os.Remove(path)
	return err
}
