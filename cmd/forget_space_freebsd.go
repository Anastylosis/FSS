//go:build freebsd

package cmd

import "syscall"

// freeSpace reports the bytes available to this user on dir's filesystem.
func freeSpace(dir string) (uint64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return bavailBytes(st.Bavail, st.Bsize)
}
