package cmd

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

// servePipes runs serveMCP as fss mcp does, with pipes for stdin and stdout.
func servePipes(ctx context.Context, t *testing.T, c *config.Config, wait time.Duration) (*mcp.ClientSession, *jobRegistry, chan error) {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	jobs := newJobRegistry()
	served := make(chan error, 1)
	go func() {
		err := serveMCP(ctx, newMCPServerJobs(c, "", jobs), jobs, inR, outW, wait)
		_ = outW.Close() // as the end of the process does
		served <- err
	}()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(context.Background(), &mcp.IOTransport{Reader: outR, Writer: inW}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cs, jobs, served
}

func TestServeMCPSavesJobsWhenTheClientLeaves(t *testing.T) {
	c := newJobsConfig(t)
	held := jobsHold(t, "held")
	cs, jobs, served := servePipes(context.Background(), t, c, time.Hour)
	var out scrapeOutput
	for _, names := range [][]string{{"held", "rest"}, {"waiting"}} {
		if _, err := jobsCall(context.Background(), cs, "scrape", map[string]any{"urls": jobsURLs(names...), "background": true}, &out); err != nil {
			t.Fatal(err)
		}
	}
	<-held.started
	_ = cs.Close()
	if err := <-served; err != nil {
		t.Errorf("serveMCP = %v", err)
	}
	if n := scenesOnDisk(t, c.OutDir, "held"); n != 2 {
		t.Errorf("partial save: %d scenes", n)
	}
	if ran := jobsSc.ran(); len(ran) != 1 {
		t.Errorf("ran %v", ran)
	}
	if _, err := jobs.start("test", &scrapeJob{}, func(context.Context) error { return nil }); err == nil {
		t.Error("a closed registry took a job")
	}
}

// ctx ends on a signal. The SDK alone would wait for the ordinary call to
// finish by itself.
func TestServeMCPSavesWhenToldToStop(t *testing.T) {
	c := newJobsConfig(t)
	held := jobsHold(t, "held")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cs, _, served := servePipes(ctx, t, c, time.Hour)
	called := make(chan struct{})
	go func() {
		defer close(called)
		_, _ = jobsCall(context.Background(), cs, "scrape", map[string]any{"urls": jobsURLs("held")}, &scrapeOutput{})
	}()
	<-held.started
	if _, err := jobsCall(context.Background(), cs, "scrape", map[string]any{"urls": jobsURLs("waiting"), "background": true}, &scrapeOutput{}); err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-served; !errors.Is(err, context.Canceled) {
		t.Errorf("serveMCP = %v", err)
	}
	_ = cs.Close()
	<-called
	if n := scenesOnDisk(t, c.OutDir, "held"); n != 2 {
		t.Errorf("partial save: %d scenes", n)
	}
	if ran := jobsSc.ran(); len(ran) != 1 {
		t.Errorf("ran %v", ran)
	}
}

func TestServeMCPDoesNotWaitForever(t *testing.T) {
	c := newJobsConfig(t)
	stuck := jobsControl(t, "stuck", &jobsCtl{hold: true, stuck: true})
	cs, jobs, served := servePipes(context.Background(), t, c, time.Nanosecond)
	if _, err := jobsCall(context.Background(), cs, "scrape", map[string]any{"urls": jobsURLs("stuck"), "background": true}, &scrapeOutput{}); err != nil {
		t.Fatal(err)
	}
	<-stuck.started
	_ = cs.Close()
	if err := <-served; err == nil || !strings.Contains(err.Error(), "still running") {
		t.Errorf("serveMCP = %v", err)
	}
	close(stuck.release)
	<-jobs.close()
}

const (
	childURL    = "https://mcpjobs-child.example/studio"
	childMarker = "child scrape is holding"
)

// childScraper runs in a real fss process: it says on stderr that its scenes
// have arrived, then waits to be cancelled.
type childScraper struct{}

func (childScraper) ID() string               { return "mcpjobschild" }
func (childScraper) Patterns() []string       { return nil }
func (childScraper) MatchesURL(s string) bool { return s == childURL }
func (childScraper) ListScenes(ctx context.Context, u string, _ scraper.ListOpts) (<-chan scraper.SceneResult, error) {
	ch := make(chan scraper.SceneResult)
	go func() {
		defer close(ch)
		for _, id := range []string{"a", "b", "c"} {
			ch <- scraper.Scene(models.Scene{ID: id, SiteID: "mcpjobschild", StudioURL: u, Title: id, URL: u + "/" + id})
		}
		_, _ = io.WriteString(os.Stderr, childMarker+"\n")
		<-ctx.Done()
	}()
	return ch, nil
}

func init() { scraper.Register(childScraper{}) }

type childServer struct {
	cmd    *exec.Cmd
	cs     *mcp.ClientSession
	stderr io.Closer
	dir    string
}

// startChildServer runs fss mcp as a process with a scrape in the background
// that has collected three scenes.
func startChildServer(ctx context.Context, t *testing.T, background bool) *childServer {
	t.Helper()
	if testing.Short() {
		t.Skip("spawns a process")
	}
	s := &childServer{cmd: fssProcess(ctx, t, "mcp"), dir: t.TempDir()}
	cfgHome := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cfgHome, "fss"), 0o700); err != nil {
		t.Fatal(err)
	}
	yaml := "out_dir: '" + s.dir + "'\ncreators_dir: '" + t.TempDir() + "'\n"
	if err := os.WriteFile(filepath.Join(cfgHome, "fss", "config.yaml"), []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	s.cmd.Env = append(s.cmd.Env, "XDG_CONFIG_HOME="+cfgHome)
	stdin, err := s.cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := s.cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := s.cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	s.stderr = stderr
	if err := s.cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if s.cs, err = mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).
		Connect(ctx, &mcp.IOTransport{Reader: stdout, Writer: stdin}, nil); err != nil {
		t.Fatal(err)
	}
	args := map[string]any{"urls": []string{childURL}, "background": background}
	if background {
		if _, err := jobsCall(ctx, s.cs, "scrape", args, &scrapeOutput{}); err != nil {
			t.Fatal(err)
		}
	} else {
		go func() { _, _ = jobsCall(ctx, s.cs, "scrape", args, &scrapeOutput{}) }()
	}
	var seen strings.Builder
	sc := bufio.NewScanner(stderr)
	for sc.Scan() {
		if sc.Text() == childMarker {
			return s
		}
		seen.WriteString(sc.Text() + "\n")
	}
	t.Fatalf("the child never scraped; stderr:\n%s", seen.String())
	return nil
}

func (s *childServer) checkSaved(t *testing.T) {
	t.Helper()
	if err := s.cmd.Wait(); err != nil {
		t.Errorf("exit: %v", err)
	}
	got, err := store.NewFlat(s.dir, []string{"json"}).Load(store.KeyFor(childURL))
	if err != nil || len(got) != 3 {
		t.Errorf("partial save: %d scenes, %v", len(got), err)
	}
}

// The client dies: stdin ends, and nobody reads stdout and stderr any more.
func TestProcess_mcpSavesJobWhenTheClientDies(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	s := startChildServer(ctx, t, true)
	_ = s.stderr.Close()
	_ = s.cs.Close()
	s.checkSaved(t)
}

func TestProcess_mcpSavesOnSignal(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("a process cannot be sent a signal here")
	}
	for name, background := range map[string]bool{"job": true, "ordinary call": false} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			s := startChildServer(ctx, t, background)
			if err := s.cmd.Process.Signal(os.Interrupt); err != nil {
				t.Fatal(err)
			}
			_ = s.stderr.Close()
			s.checkSaved(t)
		})
	}
}
