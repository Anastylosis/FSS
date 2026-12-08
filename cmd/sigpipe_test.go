package cmd

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

const sigpipeURL = "https://sigpipe.example"

// sigpipeScraper sends its scenes and total only after a pause, so a reader
// that goes away after the start line is gone before the first of them.
type sigpipeScraper struct{}

func (sigpipeScraper) ID() string               { return "sigpipe" }
func (sigpipeScraper) Patterns() []string       { return nil }
func (sigpipeScraper) MatchesURL(s string) bool { return s == sigpipeURL }
func (sigpipeScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		time.Sleep(700 * time.Millisecond)
		for _, id := range []string{"a", "b", "c"} {
			ch <- scraper.Scene(models.Scene{ID: id, SiteID: "sigpipe", StudioURL: u, Title: id, URL: u + "/" + id})
		}
		ch <- scraper.Progress(3)
		<-ctx.Done()
	}()
	return ch, nil
}

func init() { scraper.Register(sigpipeScraper{}) }

type failingWriter struct{ writes atomic.Int32 }

func (w *failingWriter) Write([]byte) (int, error) {
	w.writes.Add(1)
	return 0, errors.New("broken pipe")
}

func TestLineStream_failedWriteCancelsOnceAndStops(t *testing.T) {
	var fails atomic.Int32
	w := &failingWriter{}
	ls := newLineStream(w, func() { fails.Add(1) })
	for i := 0; i < 5; i++ {
		ls.emit(lineWarning, true, scrapeWarningResult{Level: levelWarn, Code: "w", Message: "m"}, nil)
	}
	ls.close()
	if fails.Load() != 1 || w.writes.Load() != 1 {
		t.Errorf("onFail called %d times, %d writes; want 1 and 1", fails.Load(), w.writes.Load())
	}
}

// The reader of --progress output going away must end the run like an
// interrupt: partial save, run record, exit code 130, not a SIGPIPE kill.
func TestProcess_progressReaderGoneSavesAndRecords(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns a process")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	dir := t.TempDir()
	c := fssProcess(ctx, t, scrapeArgs(t, dir, "--format", "json", "--progress", sigpipeURL)...)
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	c.Stdout = pw
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	_ = pw.Close()
	if _, err := bufio.NewReader(pr).ReadString('\n'); err != nil {
		t.Fatalf("reading the start line: %v", err)
	}
	_ = pr.Close()
	err = c.Wait()
	var ee *exec.ExitError
	if !errors.As(err, &ee) || ee.ExitCode() != ExitInterrupted {
		t.Fatalf("exit: %v, want code %d", err, ExitInterrupted)
	}
	got, lErr := store.NewFlat(dir, []string{"json"}).Load(store.KeyFor(sigpipeURL))
	if lErr != nil || len(got) != 3 {
		t.Errorf("partial save: %d scenes, %v", len(got), lErr)
	}
	runs, rErr := store.NewFlat(dir, []string{"json"}).Runs()
	if rErr != nil || len(runs) != 1 || runs[0].Reason != codeInterrupted {
		t.Errorf("runs = %+v, %v", runs, rErr)
	}
}
