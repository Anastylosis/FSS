//go:build !(linux || darwin || freebsd || windows)

package cmd

// freeSpace is unknown here; forget --all then copies without checking.
func freeSpace(string) (uint64, bool) { return 0, false }
