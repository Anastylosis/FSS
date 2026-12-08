package cmd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const stdinBlock = "https://stdin-block.example"

// stdinBlockScraper sends three scenes and a total without watching ctx, so
// they always reach collectScenes, then waits to be cancelled.
type stdinBlockScraper struct{}

func (stdinBlockScraper) ID() string               { return "stdinblock" }
func (stdinBlockScraper) Patterns() []string       { return nil }
func (stdinBlockScraper) MatchesURL(s string) bool { return s == stdinBlock }
func (stdinBlockScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		for _, id := range []string{"a", "b", "c"} {
			ch <- scraper.Scene(models.Scene{ID: id, SiteID: "stdinblock", StudioURL: u, Title: id, URL: u + "/" + id})
		}
		ch <- scraper.Progress(3)
		<-ctx.Done()
	}()
	return ch, nil
}

func init() { scraper.Register(stdinBlockScraper{}) }

func TestWatchCancelInput(t *testing.T) {
	long := strings.Repeat("x", 10000)
	boom := errors.New("boom")
	for _, tc := range []struct {
		name string
		in   io.Reader
		want string
	}{
		{"stop", strings.NewReader("hello\nstop\nmore\n"), "stop requested on stdin"},
		{"stop with CRLF and spaces", strings.NewReader("  stop \r\n"), "stop requested on stdin"},
		{"stop at EOF without newline", strings.NewReader("stop"), "stop requested on stdin"},
		{"eof", strings.NewReader(""), "stdin closed"},
		{"other input then EOF", strings.NewReader("hello\nSTOP\nstopped\n" + long + "stop\n" + long + "\n"), "stdin closed"},
		// An error, not EOF, proves the lines before it were read and ignored.
		{"other input then error", io.MultiReader(strings.NewReader("hello\nnope\n"+long+"\n"), errReader{boom}), "stdin unreadable (boom)"},
		{"invalid handle", (*os.File)(nil), "stdin unreadable (invalid argument)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(context.Background())
			watchCancelInput(tc.in, cancel)
			if got := context.Cause(ctx); got == nil || got.Error() != tc.want || !isStdinStop(got) {
				t.Errorf("cause = %v, want %q", got, tc.want)
			}
		})
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

func stdinOpts(t *testing.T, dir string, in io.Reader, urls ...string) (scrapeOpts, *pkgbSink, *bytes.Buffer) {
	t.Helper()
	o, sink := pkgbOpts(t, dir, urls...)
	var stderr bytes.Buffer
	o.stderr = &stderr
	o.cancelIn = in
	return o, sink, &stderr
}

func TestScrapeCore_cancelOnStdin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		send   func(w *io.PipeWriter)
		reason string
	}{
		{"eof", func(w *io.PipeWriter) { _ = w.Close() }, "stdin closed"},
		{"stop", func(w *io.PipeWriter) { _, _ = io.WriteString(w, "status\nstop\n") }, "stop requested on stdin"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			r, w := io.Pipe()
			defer func() { _ = w.Close() }()
			pkgbBlockSc.emitted = make(chan struct{})
			o, sink, stderr := stdinOpts(t, dir, r, pkgbBlock, pkgbFast+"later")
			go func() {
				<-pkgbBlockSc.emitted
				tc.send(w)
			}()
			sum, err := scrapeCore(context.Background(), pkgbCfg(), o)
			if exitCodeOf(err) != ExitInterrupted {
				t.Fatalf("exit code %d (%v), want %d", exitCodeOf(err), err, ExitInterrupted)
			}
			if !sum.Interrupted || sum.Skipped != 1 || len(sink.ev) != 3 {
				t.Errorf("summary %+v, %d events", sum, len(sink.ev))
			}
			got, lErr := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(pkgbBlock))
			if lErr != nil || len(got) != 3 {
				t.Errorf("partial save: %d scenes, %v", len(got), lErr)
			}
			if !strings.Contains(stderr.String(), "run stopped: "+tc.reason) {
				t.Errorf("stderr lacks the reason:\n%s", stderr.String())
			}
		})
	}
}

// With stdin owned by the watcher the guard prompt must not read it, even on
// a terminal in text mode; it refuses as an unattended run does.
func TestScrapeCore_cancelOnStdinNeverPrompts(t *testing.T) {
	dir := t.TempDir()
	url := pkgbFast + "noprompt"
	seed := make([]models.Scene, 20)
	for i := range seed {
		seed[i] = models.Scene{ID: "old" + string(rune('a'+i)), SiteID: "pkgbfast", StudioURL: url, Title: "t", URL: "u"}
	}
	if err := store.NewFlat(dir, []string{"json"}).Save(store.KeyFor(url), seed); err != nil {
		t.Fatal(err)
	}
	pp := &pkgbPrompt{}
	oldIn, oldTTY := promptIn, stdinIsTerminal
	promptIn, stdinIsTerminal = pp, func() bool { return true }
	defer func() { promptIn, stdinIsTerminal = oldIn, oldTTY }()

	r, w := io.Pipe()
	defer func() { _ = w.Close() }()
	o, _, _ := stdinOpts(t, dir, r, url)
	o.machine, o.emit, o.refresh = false, nil, true
	var err error
	warned := captureStderr(t, func() {
		_ = captureStdout(t, func() { _, err = scrapeCore(context.Background(), pkgbCfg(), o) })
	})
	if exitCodeOf(err) != ExitRefused {
		t.Errorf("err = %v, want refused", err)
	}
	if pp.read {
		t.Error("the prompt read stdin")
	}
	if !strings.Contains(warned, "stdin is reserved for --cancel-on-stdin-eof") {
		t.Errorf("stderr:\n%s", warned)
	}
}

// fssProcess runs this test binary as fss (see TestMain).
func fssProcess(ctx context.Context, t *testing.T, args ...string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.CommandContext(ctx, exe, args...)
	xdgDir := t.TempDir()
	c.Env = append(os.Environ(), "FSS_TEST_RUN_FSS=1", "FSS_NO_NOTICES=1",
		"XDG_CONFIG_HOME="+xdgDir+"/c", "XDG_DATA_HOME="+xdgDir+"/d", "XDG_STATE_HOME="+xdgDir+"/s", "XDG_CACHE_HOME="+xdgDir+"/k")
	return c
}

func scrapeArgs(t *testing.T, dir string, extra ...string) []string {
	return append([]string{"scrape", "--delay", "0", "--db=", "--creators-dir", t.TempDir(), "--out-dir", dir, "--output", "json"}, extra...)
}

func TestProcess_cancelOnStdin(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a process")
	}
	for _, tc := range []struct {
		name string
		stop func(io.WriteCloser)
	}{
		{"eof", func(w io.WriteCloser) { _ = w.Close() }},
		{"stop", func(w io.WriteCloser) { _, _ = io.WriteString(w, "stop\n") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			dir := t.TempDir()
			c := fssProcess(ctx, t, scrapeArgs(t, dir, "--format", "json", "--progress", "--cancel-on-stdin-eof", stdinBlock, pkgbFast+"proc")...)
			stdin, err := c.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = stdin.Close() }()
			stdout, err := c.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			c.Stderr = &stderr
			if err := c.Start(); err != nil {
				t.Fatal(err)
			}
			var lines []string
			sc := bufio.NewScanner(stdout)
			for sc.Scan() {
				lines = append(lines, sc.Text())
				// The total follows the three scenes, so they are collected.
				if strings.Contains(sc.Text(), `"type":"total"`) {
					tc.stop(stdin)
				}
			}
			err = c.Wait()
			var ee *exec.ExitError
			if !errors.As(err, &ee) || ee.ExitCode() != ExitInterrupted {
				t.Fatalf("exit: %v, want code %d\nstdout:\n%s\nstderr:\n%s", err, ExitInterrupted, strings.Join(lines, "\n"), stderr.String())
			}
			out := strings.Join(lines, "\n")
			for _, want := range []string{`"status":"interrupted","scenesSaved":3`, `"status":"skipped"`, `"interrupted":true`} {
				if !strings.Contains(out, want) {
					t.Errorf("stdout lacks %s:\n%s", want, out)
				}
			}
			got, lErr := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(stdinBlock))
			if lErr != nil || len(got) != 3 {
				t.Errorf("partial save: %d scenes, %v", len(got), lErr)
			}
		})
	}
}

// A run that finishes while stdin is still open must exit without waiting
// for stdin; without the flag a closed stdin must change nothing.
func TestProcess_stdinLeftAlone(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a process")
	}
	t.Run("flag, stdin open", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		c := fssProcess(ctx, t, scrapeArgs(t, t.TempDir(), "--cancel-on-stdin-eof", pkgbFast+"open")...)
		stdin, err := c.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stdin.Close() }()
		if out, err := c.CombinedOutput(); err != nil || ctx.Err() != nil {
			t.Fatalf("err = %v (ctx %v)\n%s", err, ctx.Err(), out)
		}
	})
	t.Run("no flag, stdin at EOF", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		dir := t.TempDir()
		c := fssProcess(ctx, t, scrapeArgs(t, dir, "--format", "json", pkgbFast+"eof")...)
		c.Stdin = strings.NewReader("")
		out, err := c.Output()
		if err != nil {
			t.Fatalf("err = %v\n%s", err, out)
		}
		if !bytes.Contains(out, []byte(`"status":"saved","scenesSaved":5`)) {
			t.Errorf("stdout:\n%s", out)
		}
	})
}
