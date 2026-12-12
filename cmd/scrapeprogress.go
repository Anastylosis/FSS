package cmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Line types --progress adds to the scrape stream.
const (
	lineStart    = "start"
	lineTotal    = "total"
	lineProgress = "progress"
	lineWarning  = "warning"

	levelWarn   = "warn"
	levelNotice = "notice"

	progressEvery = time.Second
)

type scrapeStartResult struct {
	URL     string `json:"url"`
	SiteID  string `json:"siteId,omitempty"`
	Creator string `json:"creator,omitempty"`
	Mode    string `json:"mode"`
	Index   int    `json:"index"`
	Count   int    `json:"count"`
}

type scrapeTotalResult struct {
	URL   string `json:"url"`
	Total int    `json:"total"`
}

type scrapeProgressResult struct {
	URL    string `json:"url"`
	Scenes int    `json:"scenes"`
	Total  int    `json:"total,omitempty"`
	Final  bool   `json:"final,omitempty"`
}

type scrapeWarningResult struct {
	URL     string `json:"url,omitempty"`
	Level   string `json:"level"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// runEvents turns one run into --progress lines. All methods are called from
// the run's own goroutine; the mutex only guards against a future caller that
// is not.
type runEvents struct {
	mu     sync.Mutex
	emit   func(typ string, ok bool, result any, je *jsonError)
	now    func() time.Time
	url    string
	scenes int
	total  int
	last   time.Time
}

func newRunEvents(emit func(string, bool, any, *jsonError), now func() time.Time) *runEvents {
	if now == nil {
		now = time.Now
	}
	return &runEvents{emit: emit, now: now}
}

func (e *runEvents) start(r scrapeStartResult) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.url, e.scenes, e.total, e.last = r.URL, 0, 0, e.now()
	e.emit(lineStart, true, r, nil)
}

func (e *runEvents) setTotal(n int) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if n == e.total {
		return
	}
	e.total = n
	e.emit(lineTotal, true, scrapeTotalResult{URL: e.url, Total: n}, nil)
}

func (e *runEvents) scene(n int) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.scenes = n
	if t := e.now(); t.Sub(e.last) >= progressEvery {
		e.last = t
		e.emit(lineProgress, true, scrapeProgressResult{URL: e.url, Scenes: n, Total: e.total}, nil)
	}
}

// done writes the target's final progress line and closes the target, so
// warnings after it carry no url.
func (e *runEvents) done() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.emit(lineProgress, true, scrapeProgressResult{URL: e.url, Scenes: e.scenes, Total: e.total, Final: true}, nil)
	e.url = ""
}

func (e *runEvents) warning(level, code, msg string) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.emit(lineWarning, true, scrapeWarningResult{URL: e.url, Level: level, Code: code, Message: msg}, nil)
}

func eventsOf(ctx context.Context) *runEvents {
	if v, ok := ctx.Value(runIOKey{}).(runIO); ok {
		return v.ev
	}
	return nil
}

// scrapeWarn is the scrape path's one funnel for warnings and notices: text
// goes to w byte for byte as before, and with --progress the same message also
// becomes a warning line. w may be nil for a warning already printed elsewhere.
func scrapeWarn(ctx context.Context, w io.Writer, level, code, text string) {
	if w != nil {
		_, _ = io.WriteString(w, text)
	}
	eventsOf(ctx).warning(level, code, warnMessage(text))
}

// warnMessage folds a printed warning, prefix and continuation lines
// included, into one line.
func warnMessage(text string) string {
	s := strings.TrimSpace(text)
	for _, p := range []string{"[warn] ", "[notice] ", "warning: ", "note: "} {
		s = strings.TrimPrefix(s, p)
	}
	return strings.Join(strings.Fields(s), " ")
}

// encodeScrapeLine renders one scrape envelope as a JSON line.
func encodeScrapeLine(typ string, ok bool, result any, je *jsonError) ([]byte, error) {
	env := jsonEnvelope{FormatVersion: jsonFormatVersion, Command: "scrape", Type: typ, OK: ok, Result: result, Error: je}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(env); err != nil {
		return nil, err
	}
	return []byte(b.String()), nil
}

// lineStream is the --progress writer. One goroutine owns w, so lines never
// interleave; the queue is bounded. Non-final progress lines are dropped when
// it is full; every other line waits for room, so it is never dropped.
type lineStream struct {
	ch   chan []byte
	done chan struct{}
	once sync.Once
	// werr is the first write failure; read it only after close.
	werr error
}

const lineStreamDepth = 64

// onFail is called once, from the writer goroutine, when a write fails; the
// scrape passes its cancel so a closed reader ends the run like an interrupt.
func newLineStream(w io.Writer, onFail func()) *lineStream {
	s := &lineStream{ch: make(chan []byte, lineStreamDepth), done: make(chan struct{})}
	go func() {
		defer close(s.done)
		failed := false
		for b := range s.ch {
			// After a failed write keep draining, or senders would block forever.
			if failed {
				continue
			}
			if _, err := w.Write(b); err != nil {
				failed = true
				s.werr = err
				fmt.Fprintf(os.Stderr, "writing JSON: %v\n", err)
				if onFail != nil {
					onFail()
				}
				continue
			}
			if f, ok := w.(interface{ Flush() error }); ok {
				_ = f.Flush()
			}
		}
	}()
	return s
}

func (s *lineStream) emit(typ string, ok bool, result any, je *jsonError) {
	b, err := encodeScrapeLine(typ, ok, result, je)
	if err != nil {
		fmt.Fprintf(os.Stderr, "writing JSON: %v\n", err)
		return
	}
	if p, isProgress := result.(scrapeProgressResult); isProgress && !p.Final {
		select {
		case s.ch <- b:
		default:
		}
		return
	}
	s.ch <- b
}

// failure is the write error that stopped the stream, or nil when none did or
// the reader merely went away: a closed pipe is the reader's choice, any other
// error means the output is lost and must fail the run. Call after close.
func (s *lineStream) failure() error {
	if s.werr == nil || isClosedPipe(s.werr) {
		return nil
	}
	return s.werr
}

// close waits until every queued line is written.
func (s *lineStream) close() {
	s.once.Do(func() { close(s.ch) })
	<-s.done
}
