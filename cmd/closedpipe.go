package cmd

import (
	"errors"
	"io"
	"os"
	"syscall"
)

// isClosedPipe reports whether a write failed because the reader went away,
// as opposed to the output being broken for another reason.
func isClosedPipe(err error) bool {
	return errors.Is(err, syscall.EPIPE) || errors.Is(err, io.ErrClosedPipe) ||
		errors.Is(err, os.ErrClosed) || isClosedPipeOS(err)
}
