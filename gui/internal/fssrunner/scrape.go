package fssrunner

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultGrace is how long Stop waits after closing stdin before killing.
const DefaultGrace = 15 * time.Second

// DefaultCommandLineLimit keeps a scrape's command line well under Windows'
// 32,767-character limit; longer target lists go through --targets-from.
const DefaultCommandLineLimit = 24_000

// ErrCommandLineTooLong means the targets do not fit on a command line and
// this fss is too old to read them from a file.
var ErrCommandLineTooLong = errors.New("fssrunner: too many targets for one command line, and this fss cannot read them from a file")

// withTargets puts the targets after "--", or in a private temp file passed
// as --targets-from when the command line would be too long.
func (r *Runner) withTargets(ctx context.Context, args, targets []string) ([]string, string, error) {
	if len(targets) == 0 {
		return args, "", nil
	}
	inline := append(append(append([]string(nil), args...), "--"), targets...)
	limit := r.CommandLineLimit
	if limit <= 0 {
		limit = DefaultCommandLineLimit
	}
	if commandLineLength(r.Path, inline) <= limit {
		return inline, "", nil
	}
	caps, err := r.Capabilities(ctx)
	if err != nil {
		return nil, "", err
	}
	if !caps.TargetsFrom {
		return nil, "", ErrCommandLineTooLong
	}
	f, err := os.CreateTemp("", "fss-targets-*.txt")
	if err != nil {
		return nil, "", err
	}
	name := f.Name()
	_, werr := f.WriteString(strings.Join(targets, "\n") + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		_ = os.Remove(name)
		return nil, "", werr
	}
	return append(append([]string(nil), args...), "--targets-from="+name), name, nil
}

// commandLineLength over-counts: every argument as if quoted.
func commandLineLength(path string, args []string) int {
	n := len(path) + 3
	for _, a := range args {
		n += len(a) + 3
	}
	return n
}

type ScrapeOptions struct {
	Targets []string
	Flags   []string // other scrape flags, e.g. "--full", "--db"; use --name=value
	// Progress passes --progress. Only for an fss that has it.
	Progress bool
	// CancelOnStdinEOF passes --cancel-on-stdin-eof, so closing stdin stops
	// the run cleanly. Without it Stop ends in a kill after Grace.
	CancelOnStdinEOF bool
	Grace            time.Duration // 0 means DefaultGrace
}

type ScrapeResult struct {
	ExitCode        int        `json:"exitCode"`
	Outcome         Outcome    `json:"outcome"`
	Stopped         bool       `json:"stopped"` // Stop or context cancellation asked for it
	Killed          bool       `json:"killed"`  // the grace period ran out
	Summary         *Summary   `json:"summary,omitempty"`
	Error           *ErrorInfo `json:"error,omitempty"` // the summary line's error
	Stderr          string     `json:"stderr"`
	StderrTruncated bool       `json:"stderrTruncated"`
}

// Scrape is a running `fss scrape`. Range over Events until it is closed,
// then call Wait; or never read Events and just call Wait, which discards
// what was not received.
type Scrape struct {
	targetsFile string
	r           *Runner
	cmd         *exec.Cmd
	args        []string
	stdin       io.WriteCloser
	stdout      *os.File
	stderr      *tailBuffer
	grace       time.Duration

	q      *eventQueue
	events chan Event

	stopReq     chan struct{}
	stopOnce    sync.Once
	stdinOnce   sync.Once
	discard     chan struct{}
	discardOnce sync.Once
	procExited  chan struct{}
	readDone    chan struct{}
	watchDone   chan struct{}
	pumpDone    chan struct{}
	finished    chan struct{}
	stopped     atomic.Bool
	killed      atomic.Bool

	mu         sync.Mutex
	summary    *Summary
	summaryErr *ErrorInfo
	res        ScrapeResult
	resErr     error
}

// StartScrape starts a scrape. It returns ErrBusy while another scrape from
// this Runner is still running; queueing is left to the caller (one
// invocation with several targets is the better tool).
func (r *Runner) StartScrape(ctx context.Context, o ScrapeOptions) (*Scrape, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	args := []string{"scrape", "--format=json"}
	if o.Progress {
		args = append(args, "--progress")
	}
	if o.CancelOnStdinEOF {
		args = append(args, "--cancel-on-stdin-eof")
	}
	args = append(args, o.Flags...)
	grace := o.Grace
	if grace <= 0 {
		grace = DefaultGrace
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active != nil {
		return nil, ErrBusy
	}
	args, targetsFile, err := r.withTargets(ctx, args, o.Targets)
	if err != nil {
		return nil, err
	}
	removeTargets := func() {
		if targetsFile != "" {
			_ = os.Remove(targetsFile)
		}
	}
	cmd, stderr := r.command(args)
	pr, pw, err := os.Pipe()
	if err != nil {
		removeTargets()
		return nil, err
	}
	cmd.Stdout = pw
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = pr.Close()
		_ = pw.Close()
		removeTargets()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = pr.Close()
		_ = pw.Close()
		removeTargets()
		return nil, &ProcessError{Args: args, ExitCode: -1, Err: err}
	}
	_ = pw.Close()

	s := &Scrape{
		targetsFile: targetsFile,
		r:           r, cmd: cmd, args: args, stdin: stdin, stdout: pr, stderr: stderr, grace: grace,
		q:          newEventQueue(),
		events:     make(chan Event, 16),
		stopReq:    make(chan struct{}),
		discard:    make(chan struct{}),
		procExited: make(chan struct{}),
		readDone:   make(chan struct{}),
		watchDone:  make(chan struct{}),
		pumpDone:   make(chan struct{}),
		finished:   make(chan struct{}),
	}
	r.active = s
	go s.read()
	go s.pump()
	go s.watch(ctx)
	go s.wait()
	return s, nil
}

func (s *Scrape) Events() <-chan Event { return s.events }

// Done is closed once the process has exited and the runner is free again.
// It does not mean every event was received: range Events for that.
func (s *Scrape) Done() <-chan struct{} { return s.finished }

func (s *Scrape) Args() []string { return append([]string(nil), s.args...) }

// Stop closes fss's stdin and kills it if it has not exited after the grace
// period. It does not wait; use Wait or Done.
func (s *Scrape) Stop() {
	s.stopOnce.Do(func() { close(s.stopReq) })
}

// Wait blocks until the run is over and returns how it ended. The error is
// nil on exit code 0, a *CommandError when the summary line carried one, and
// a *ProcessError otherwise.
func (s *Scrape) Wait() (ScrapeResult, error) {
	<-s.finished
	s.discardOnce.Do(func() { close(s.discard) })
	<-s.pumpDone
	return s.res, s.resErr
}

// maxLineBytes bounds one line of the stream. A real line holds one studio's
// result and stays far below it; a variable so a test can lower it.
var maxLineBytes = 16 << 20

// ErrLineTooLong is the code of the event that stands in for a skipped line.
const ErrLineTooLong = "line_too_long"

func (s *Scrape) read() {
	defer close(s.readDone)
	defer s.q.close()
	br := bufio.NewReaderSize(s.stdout, 64<<10)
	for {
		line, tooLong, err := readLine(br, maxLineBytes)
		switch {
		case tooLong:
			s.q.push(Event{
				Type: EventUnknown, DecodeError: "a line of fss output was longer than the limit and was skipped",
				Error: &ErrorInfo{Code: ErrLineTooLong, Message: "a line of fss output was longer than the limit and was skipped"},
			})
		case len(line) > 0:
			if ev := ParseLine(line); len(ev.Raw) > 0 {
				if ev.Summary != nil {
					s.mu.Lock()
					s.summary, s.summaryErr = ev.Summary, ev.Error
					s.mu.Unlock()
				}
				s.q.push(ev)
			}
		}
		if err != nil {
			return
		}
	}
}

// readLine reads up to the next newline, keeping at most limit bytes: a longer
// line is read through and dropped, so memory stays bounded.
func readLine(br *bufio.Reader, limit int) (line []byte, tooLong bool, err error) {
	for {
		part, e := br.ReadSlice('\n')
		if !tooLong {
			if len(line)+len(part) > limit {
				line, tooLong = nil, true
			} else {
				line = append(line, part...)
			}
		}
		if errors.Is(e, bufio.ErrBufferFull) {
			continue
		}
		return line, tooLong, e
	}
}

func (s *Scrape) closeStdin() {
	s.stdinOnce.Do(func() { _ = s.stdin.Close() })
}

func (s *Scrape) watch(ctx context.Context) {
	defer close(s.watchDone)
	select {
	case <-s.procExited:
		return
	case <-ctx.Done():
	case <-s.stopReq:
	}
	s.stopped.Store(true)
	s.closeStdin()
	t := time.NewTimer(s.grace)
	defer t.Stop()
	select {
	case <-s.procExited:
	case <-t.C:
		s.killed.Store(true)
		_ = killTree(s.cmd)
	}
}

func (s *Scrape) wait() {
	waitErr := s.cmd.Wait()
	close(s.procExited)
	// A surviving grandchild could hold stdout open; don't wait on it forever.
	t := time.NewTimer(ioWaitDelay)
	select {
	case <-s.readDone:
	case <-t.C:
	}
	t.Stop()
	_ = s.stdout.Close()
	<-s.readDone
	<-s.watchDone
	s.closeStdin()

	if s.targetsFile != "" {
		_ = os.Remove(s.targetsFile)
	}
	s.res, s.resErr = s.result(waitErr)
	s.r.mu.Lock()
	if s.r.active == s {
		s.r.active = nil
	}
	s.r.mu.Unlock()
	close(s.finished)
}

func (s *Scrape) result(waitErr error) (ScrapeResult, error) {
	s.mu.Lock()
	res := ScrapeResult{
		ExitCode:        s.cmd.ProcessState.ExitCode(),
		Stopped:         s.stopped.Load(),
		Killed:          s.killed.Load(),
		Summary:         s.summary,
		Error:           s.summaryErr,
		Stderr:          s.stderr.String(),
		StderrTruncated: s.stderr.Truncated(),
	}
	s.mu.Unlock()
	res.Outcome = OutcomeOf(res.ExitCode)
	if res.Killed {
		res.Outcome = OutcomeKilled
	}
	switch {
	case res.Outcome == OutcomeSuccess:
		return res, nil
	case res.Killed:
		return res, &ProcessError{Args: s.args, ExitCode: res.ExitCode, Stderr: res.Stderr,
			Err: errors.New("killed after the grace period")}
	case res.Error != nil:
		return res, commandError("scrape", res.Error, res.ExitCode, res.Stderr)
	}
	var ee *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &ee) {
		return res, &ProcessError{Args: s.args, ExitCode: res.ExitCode, Stderr: res.Stderr, Err: waitErr}
	}
	return res, &ProcessError{Args: s.args, ExitCode: res.ExitCode, Stderr: res.Stderr,
		Err: errors.New("no summary line")}
}

func (s *Scrape) pump() {
	defer close(s.pumpDone)
	defer close(s.events)
	for {
		ev, ok, closed := s.q.pop()
		if ok {
			// Prefer delivery while the buffer has room: a bare select would
			// pick discard at random and drop the tail of the stream.
			select {
			case s.events <- ev:
				continue
			default:
			}
			select {
			case s.events <- ev:
				continue
			case <-s.discard:
				return
			}
		}
		if closed {
			return
		}
		select {
		case <-s.q.notify:
		case <-s.discard:
			return
		}
	}
}

// eventQueue is unbounded so a slow consumer never stalls fss's stdout.
type eventQueue struct {
	mu     sync.Mutex
	items  []Event
	closed bool
	notify chan struct{}
}

func newEventQueue() *eventQueue { return &eventQueue{notify: make(chan struct{}, 1)} }

func (q *eventQueue) push(ev Event) {
	q.mu.Lock()
	q.items = append(q.items, ev)
	q.mu.Unlock()
	q.wake()
}

func (q *eventQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.wake()
}

func (q *eventQueue) wake() {
	select {
	case q.notify <- struct{}{}:
	default:
	}
}

func (q *eventQueue) pop() (ev Event, ok, closed bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.items) > 0 {
		ev = q.items[0]
		q.items[0] = Event{}
		q.items = q.items[1:]
		return ev, true, false
	}
	return Event{}, false, q.closed
}
