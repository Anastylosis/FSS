package cmd

import (
	"errors"
	"syscall"
)

// isClosedPipeOS matches the Windows codes a write to a closed pipe returns:
// ERROR_BROKEN_PIPE, ERROR_NO_DATA and ERROR_PIPE_NOT_CONNECTED.
func isClosedPipeOS(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case 109, 232, 233:
		return true
	}
	return false
}
