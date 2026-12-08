package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// noPromptKey marks a run whose stdin belongs to the cancel watcher.
type noPromptKey struct{}

// stdinStop is why a --cancel-on-stdin-eof run was cancelled.
type stdinStop struct{ reason string }

func (s *stdinStop) Error() string { return s.reason }

func isStdinStop(err error) bool {
	var s *stdinStop
	return errors.As(err, &s)
}

// watchCancelInput cancels on a line "stop", on EOF, or on any read error: a
// stdin that cannot be read (a closed or invalid handle) can never deliver a
// stop, so the run must not outlive it. Other lines are ignored. The blocked
// Read cannot be interrupted portably; it does not need to be, because the
// process exits when the run ends whatever this goroutine is doing.
func watchCancelInput(r io.Reader, cancel context.CancelCauseFunc) {
	br := bufio.NewReaderSize(r, 4096)
	for {
		line, err := br.ReadSlice('\n')
		for errors.Is(err, bufio.ErrBufferFull) {
			// Too long to be "stop"; skip to its end.
			line = nil
			_, err = br.ReadSlice('\n')
		}
		if strings.TrimSpace(string(line)) == "stop" {
			cancel(&stdinStop{"stop requested on stdin"})
			return
		}
		if errors.Is(err, io.EOF) {
			cancel(&stdinStop{"stdin closed"})
			return
		}
		if err != nil {
			cancel(&stdinStop{fmt.Sprintf("stdin unreadable (%v)", err)})
			return
		}
	}
}
