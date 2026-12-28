package fssrunner

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

// ConfigInitResult is `fss config init --format json`.
type ConfigInitResult struct {
	Path    string `json:"path"`
	Created bool   `json:"created"`
	DB      string `json:"db"`
	OutDir  string `json:"outDir"`
}

// ConfigInit creates fss's config file with the database on: db "" means
// the standard location. fss refuses to replace an existing file.
func (r *Runner) ConfigInit(ctx context.Context, db string) (ConfigInitResult, error) {
	flag := "--db"
	if db != "" {
		flag = "--db=" + db
	}
	return result(Call[ConfigInitResult](ctx, r, "config", "init", flag))
}

// ConfigSetResult is `fss config set --format json`; Value and Previous are
// nil when the key is not in the file.
type ConfigSetResult struct {
	Path     string `json:"path"`
	Key      string `json:"key"`
	Value    any    `json:"value"`
	Previous any    `json:"previous"`
}

// ConfigSet changes one key in place; fss leaves the rest of the file alone
// and refuses anything it cannot edit safely.
func (r *Runner) ConfigSet(ctx context.Context, key, value string, unset bool) (ConfigSetResult, error) {
	args := []string{"config", "set"}
	if unset {
		args = append(args, "--unset", "--", key)
	} else {
		args = append(args, "--", key, value)
	}
	return result(Call[ConfigSetResult](ctx, r, args...))
}

// ImportSummary is what `fss import` reported. It has no --format json, so
// this is read from its text, which cmd/testdata/golden/import*.text.golden pin.
type ImportSummary struct {
	DryRun  bool          `json:"dryRun"`
	Studios int           `json:"studios"`
	Scenes  int           `json:"scenes"`
	Files   int           `json:"files"`
	Skipped []SkippedFile `json:"skipped"`
	// NoFiles: the folder held no .json files at all.
	NoFiles bool   `json:"noFiles"`
	Output  string `json:"output"`
}

// SkippedFile is a file import could not use, with fss's reason.
type SkippedFile struct {
	File   string `json:"file"`
	Reason string `json:"reason"`
}

var (
	importLine    = regexp.MustCompile(`^  .*  →  (\S+) \((\d+) scene\(s\)\)$`)
	importDone    = regexp.MustCompile(`^Done: (?:would import|imported) (\d+) scene\(s\) from (\d+) file\(s\)(?:, (\d+) file\(s\) skipped)?$`)
	importWarning = regexp.MustCompile(`^warning: (.+?): (.+)$`)
)

// ParseImport reads `fss import` output. ok is false when there is no
// closing "Done:" line, i.e. import stopped before going through the files.
func ParseImport(stdout, stderr string) (ImportSummary, bool) {
	var s ImportSummary
	studios := map[string]bool{}
	done := false
	sc := bufio.NewScanner(strings.NewReader(stdout))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if m := importLine.FindStringSubmatch(line); m != nil {
			studios[m[1]] = true
			continue
		}
		if m := importDone.FindStringSubmatch(line); m != nil {
			s.Scenes, _ = strconv.Atoi(m[1])
			s.Files, _ = strconv.Atoi(m[2])
			done = true
		}
	}
	s.Studios = len(studios)
	s.Skipped = []SkippedFile{}
	for _, l := range strings.Split(stderr, "\n") {
		if m := importWarning.FindStringSubmatch(strings.TrimRight(l, "\r")); m != nil && !strings.HasPrefix(m[1], "--") {
			s.Skipped = append(s.Skipped, SkippedFile{File: m[1], Reason: m[2]})
		}
	}
	return s, done
}

// Import runs `fss import` on one folder into the configured database. A run
// that skipped some files still returns its summary, without an error.
func (r *Runner) Import(ctx context.Context, dir string, dryRun bool) (ImportSummary, error) {
	args := []string{"import"}
	if dryRun {
		args = append(args, "--dry-run")
	}
	args = append(args, "--", dir)
	cmd, stderr := r.command(args)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	var out bytes.Buffer
	copied := make(chan struct{})
	go func() {
		// Keeps only what ParseImport needs, so a huge library stays bounded.
		sc := bufio.NewScanner(pr)
		sc.Buffer(make([]byte, 64<<10), 1<<20)
		for sc.Scan() {
			l := sc.Text()
			if importLine.MatchString(l) || strings.HasPrefix(l, "Done: ") || strings.HasPrefix(l, "No database at ") {
				out.WriteString(l + "\n")
			}
		}
		_, _ = io.Copy(io.Discard, pr)
		close(copied)
	}()
	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		<-copied
		return ImportSummary{}, &ProcessError{Args: args, ExitCode: -1, Err: err}
	}
	stop := context.AfterFunc(ctx, func() { _ = killTree(cmd) })
	runErr := cmd.Wait()
	stop()
	_ = pw.Close()
	<-copied
	if ctx.Err() != nil {
		return ImportSummary{}, ctx.Err()
	}
	code := 0
	var ee *exec.ExitError
	if errors.As(runErr, &ee) {
		code = ee.ExitCode()
	} else if runErr != nil {
		return ImportSummary{}, &ProcessError{Args: args, ExitCode: -1, Stderr: stderr.String(), Err: runErr}
	}
	s, done := ParseImport(out.String(), stderr.String())
	s.DryRun, s.Output = dryRun, strings.TrimSpace(out.String()+"\n"+stderr.String())
	switch {
	case done && (code == 0 || code == 1):
		return s, nil
	case code == 1 && strings.Contains(stderr.String(), "no .json files found"):
		s.NoFiles = true
		return s, nil
	}
	return s, &ProcessError{Args: args, ExitCode: code, Stderr: stderr.String(), Err: errors.New("import did not finish")}
}
