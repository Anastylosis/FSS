//go:build !windows && !plan9

package cmd

import (
	"os/signal"
	"syscall"
)

// ignoreSIGPIPE turns a write to a closed stdout into an EPIPE error rather
// than a process kill, so the run can save before it exits.
func ignoreSIGPIPE() { signal.Ignore(syscall.SIGPIPE) }
