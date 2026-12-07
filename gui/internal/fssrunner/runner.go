package fssrunner

import (
	"bytes"
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ioWaitDelay bounds how long Wait waits for output pipes after fss exits.
const ioWaitDelay = 2 * time.Second

// Runner runs one fss binary. Set its fields before first use. One-shot calls
// may run concurrently with each other and with a scrape; scrapes are one at
// a time.
type Runner struct {
	Path        string
	Env         []string // appended to the GUI's own environment
	Dir         string
	StderrLimit int // bytes of stderr kept per call; 0 means DefaultStderrLimit
	// CommandLineLimit is where a scrape switches to --targets-from; 0 means
	// DefaultCommandLineLimit.
	CommandLineLimit int

	mu     sync.Mutex
	active *Scrape
}

func New(path string) *Runner { return &Runner{Path: path} }

func (r *Runner) command(args []string) (*exec.Cmd, *tailBuffer) {
	cmd := exec.Command(r.Path, args...)
	cmd.Dir = r.Dir
	if len(r.Env) > 0 {
		cmd.Env = append(os.Environ(), r.Env...)
	}
	setProcAttr(cmd)
	stderr := newTailBuffer(r.StderrLimit)
	cmd.Stderr = stderr
	cmd.WaitDelay = ioWaitDelay
	return cmd, stderr
}

// Call runs `fss <args> --format=json` and decodes the envelope. args must
// start with the command words; put positionals after a "--". When fss
// reports a failure the envelope comes back as well as a *CommandError,
// because some commands (doctor) still fill in result.
func Call[T any](ctx context.Context, r *Runner, args ...string) (*Envelope[T], error) {
	args = withFormat(args)
	cmd, stderr := r.command(args)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, &ProcessError{Args: args, ExitCode: -1, Err: err}
	}
	stop := context.AfterFunc(ctx, func() { _ = killTree(cmd) })
	runErr := cmd.Wait()
	stop()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("fss %s: %w", strings.Join(args, " "), ctx.Err())
	}
	code := 0
	if runErr != nil {
		var ee *exec.ExitError
		if !errors.As(runErr, &ee) {
			return nil, &ProcessError{Args: args, ExitCode: -1, Stderr: stderr.String(), Err: runErr}
		}
		code = ee.ExitCode()
	}

	var env Envelope[T]
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		return nil, &ProcessError{Args: args, ExitCode: code, Stderr: stderr.String(),
			Err: fmt.Errorf("decoding output: %w", err)}
	}
	if !env.OK {
		return &env, commandError(env.Command, env.Error, code, stderr.String())
	}
	if code != 0 {
		return &env, &ProcessError{Args: args, ExitCode: code, Stderr: stderr.String(),
			Err: errors.New("envelope says ok but the exit code is not 0")}
	}
	return &env, nil
}

// withFormat inserts --format=json before any "--": fss looks for it only
// there when reporting errors that happen before the command runs.
func withFormat(args []string) []string {
	out := make([]string, 0, len(args)+1)
	for i, a := range args {
		if a == "--" {
			out = append(out, "--format=json")
			return append(out, args[i:]...)
		}
		out = append(out, a)
	}
	return append(out, "--format=json")
}

func result[T any](env *Envelope[T], err error) (T, error) {
	var zero T
	if env == nil {
		return zero, err
	}
	return env.Result, err
}

// Handshake runs `version --offline`, which makes no network request.
func (r *Runner) Handshake(ctx context.Context) (Handshake, error) {
	env, err := Call[BuildInfo](ctx, r, "version", "--offline")
	if env == nil {
		return Handshake{}, err
	}
	return Handshake{FormatVersion: env.FormatVersion, BuildInfo: env.Result}, err
}

func (r *Runner) Version(ctx context.Context) (VersionResult, error) {
	return result(Call[VersionResult](ctx, r, "version"))
}

func (r *Runner) Check(ctx context.Context, url string) (CheckResult, error) {
	return result(Call[CheckResult](ctx, r, "check", "--", url))
}

// StudiosQuery holds the `list-studios` options. DB "" means the configured
// database.
type StudiosQuery struct {
	DB     string
	Filter string
	Sort   string // added, name or scraped
	Asc    bool
	Limit  int
	Offset int
}

func (r *Runner) ListStudios(ctx context.Context, q StudiosQuery) (StudiosResult, error) {
	args := []string{"list-studios", dbFlag(q.DB)}
	args = appendStr(args, "filter", q.Filter)
	args = appendStr(args, "sort", q.Sort)
	args = appendBool(args, "asc", q.Asc)
	args = appendInt(args, "limit", q.Limit)
	// Always a paging flag, so total and hasMore are always in the result.
	args = append(args, "--offset="+strconv.Itoa(q.Offset))
	return result(Call[StudiosResult](ctx, r, args...))
}

// SceneSource picks what `scenes` reads, as the --json/--db/--dir flags do.
type SceneSource struct {
	UseDB          bool
	DB             string // with UseDB; "" means the configured database
	Dir            string
	JSON           []string
	FromStudio     []string
	FromPerformer  []string
	FromCreator    []string
	CreatorsDir    string
	IncludeDeleted bool
}

type ScenesQuery struct {
	Source       SceneSource
	Title        string
	Tags         []string
	Site         string
	Since        string
	Until        string
	AddedSince   string
	RemovedSince string
	OnlyDeleted  bool
	Sort         string // date, added, scraped, removed or title
	Asc          bool
	Limit        int
	Offset       int
	Brief        bool
}

func (r *Runner) Scenes(ctx context.Context, q ScenesQuery) (ScenesResult, error) {
	s := q.Source
	args := []string{"scenes"}
	if s.UseDB {
		args = append(args, dbFlag(s.DB))
	}
	args = appendStr(args, "dir", s.Dir)
	args = appendList(args, "json", s.JSON)
	args = appendList(args, "from-studio", s.FromStudio)
	args = appendList(args, "from-performer", s.FromPerformer)
	args = appendList(args, "from-creator", s.FromCreator)
	args = appendStr(args, "creators-dir", s.CreatorsDir)
	args = appendBool(args, "include-deleted", s.IncludeDeleted)
	args = appendStr(args, "title", q.Title)
	args = appendList(args, "tag", q.Tags)
	args = appendStr(args, "site", q.Site)
	args = appendStr(args, "since", q.Since)
	args = appendStr(args, "until", q.Until)
	args = appendStr(args, "added-since", q.AddedSince)
	args = appendStr(args, "removed-since", q.RemovedSince)
	args = appendBool(args, "only-deleted", q.OnlyDeleted)
	args = appendStr(args, "sort", q.Sort)
	args = appendBool(args, "asc", q.Asc)
	args = appendInt(args, "limit", q.Limit)
	args = appendInt(args, "offset", q.Offset)
	args = appendBool(args, "brief", q.Brief)
	return result(Call[ScenesResult](ctx, r, args...))
}

// Creators runs `creators`. dir "" means the configured creators.d.
func (r *Runner) Creators(ctx context.Context, dir string) (CreatorsResult, error) {
	return result(Call[CreatorsResult](ctx, r, appendStr([]string{"creators"}, "creators-dir", dir)...))
}

func (r *Runner) ConfigPath(ctx context.Context) (ConfigPathResult, error) {
	return result(Call[ConfigPathResult](ctx, r, "config", "path"))
}

// Doctor runs `doctor`. A failing check returns the filled result together
// with a *CommandError.
func (r *Runner) Doctor(ctx context.Context) (DoctorResult, error) {
	return result(Call[DoctorResult](ctx, r, "doctor"))
}

// Valued flags always use --name=value: --db has an optional value, and a
// value starting with "-" must not be read as a flag.
func dbFlag(path string) string {
	if path == "" {
		return "--db"
	}
	return "--db=" + path
}

func appendStr(args []string, name, v string) []string {
	if v == "" {
		return args
	}
	return append(args, "--"+name+"="+v)
}

func appendBool(args []string, name string, v bool) []string {
	if !v {
		return args
	}
	return append(args, "--"+name)
}

func appendInt(args []string, name string, v int) []string {
	if v == 0 {
		return args
	}
	return append(args, "--"+name+"="+strconv.Itoa(v))
}

// appendList repeats the flag; each value is CSV-quoted because fss's slice
// flags split on commas.
func appendList(args []string, name string, vs []string) []string {
	for _, v := range vs {
		args = append(args, "--"+name+"="+csvField(v))
	}
	return args
}

func csvField(v string) string {
	if !strings.ContainsAny(v, ",\"\n\r") {
		return v
	}
	var b strings.Builder
	w := csv.NewWriter(&b)
	_ = w.Write([]string{v})
	w.Flush()
	return strings.TrimRight(b.String(), "\r\n")
}
