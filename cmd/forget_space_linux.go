//go:build linux

package cmd

import "syscall"

// freeSpace reports the bytes available to this user on dir's filesystem.
func freeSpace(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	// Bavail counts fragment-size blocks; Frsize is 0 on some old kernels.
	size := uint64(st.Frsize) //nolint:unconvert // field types differ per arch
	if size == 0 {
		size = uint64(st.Bsize) //nolint:unconvert // field types differ per arch
	}
	return uint64(st.Bavail) * size, true //nolint:unconvert // field types differ per arch
}
