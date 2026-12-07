package fssrunner

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"sync"
	"time"
)

// ConfigValue is one key of `config get`; Value is a number for delay and a
// string otherwise.
type ConfigValue struct {
	Set   bool `json:"set"`
	Value any  `json:"value"`
}

// ConfigGetResult is `fss config get --format json`.
type ConfigGetResult struct {
	Path            string                 `json:"path"`
	Exists          bool                   `json:"exists"`
	Values          map[string]ConfigValue `json:"values"`
	Database        string                 `json:"database"`
	DatabaseExists  bool                   `json:"databaseExists"`
	DefaultDatabase string                 `json:"defaultDatabase"`
}

// ConfigGet reads the settings fss uses. An unreadable config is a
// *CommandError with code "config"; the result still names the file.
func (r *Runner) ConfigGet(ctx context.Context) (ConfigGetResult, error) {
	return result(Call[ConfigGetResult](ctx, r, "config", "get"))
}

// Capabilities are the fss additions this app relies on that formatVersion
// does not announce: they arrived in one release, after formatVersion 1.
type Capabilities struct {
	ConfigEdit  bool `json:"configEdit"`  // config get/set, config init --db
	TargetsFrom bool `json:"targetsFrom"` // scrape --targets-from
}

var (
	reConfigGet   = regexp.MustCompile(`(?m)^\s+get\s`)
	reTargetsFrom = regexp.MustCompile(`--targets-from\b`)
)

type capsEntry struct {
	size  int64
	mtime time.Time
	caps  Capabilities
}

var (
	capsMu    sync.Mutex
	capsCache = map[string]capsEntry{}
)

// Capabilities reads `--help`, whose command and flag names stay ASCII in
// every language. The answer is cached per binary and dropped when the file
// changes, so an fss update is noticed.
func (r *Runner) Capabilities(ctx context.Context) (Capabilities, error) {
	fi, err := os.Stat(r.Path)
	if err != nil {
		return Capabilities{}, &ProcessError{Args: []string{"--help"}, ExitCode: -1, Err: err}
	}
	capsMu.Lock()
	e, ok := capsCache[r.Path]
	capsMu.Unlock()
	if ok && e.size == fi.Size() && e.mtime.Equal(fi.ModTime()) {
		return e.caps, nil
	}
	cfg, err := r.help(ctx, "config", "--help")
	if err != nil {
		return Capabilities{}, err
	}
	scrape, err := r.help(ctx, "scrape", "--help")
	if err != nil {
		return Capabilities{}, err
	}
	caps := Capabilities{ConfigEdit: reConfigGet.Match(cfg), TargetsFrom: reTargetsFrom.Match(scrape)}
	capsMu.Lock()
	capsCache[r.Path] = capsEntry{size: fi.Size(), mtime: fi.ModTime(), caps: caps}
	capsMu.Unlock()
	return caps, nil
}

func (r *Runner) help(ctx context.Context, args ...string) ([]byte, error) {
	cmd, stderr := r.command(args)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return nil, &ProcessError{Args: args, ExitCode: -1, Err: err}
	}
	stop := context.AfterFunc(ctx, func() { _ = killTree(cmd) })
	err := cmd.Wait()
	stop()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		code := -1
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		return nil, &ProcessError{Args: args, ExitCode: code, Stderr: stderr.String(), Err: err}
	}
	return out.Bytes(), nil
}
