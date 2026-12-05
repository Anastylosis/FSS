package store

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// RunLogName is the flat store's run history, one JSON object per line in
// out_dir. It is not a studio file: its .jsonl extension keeps it out of every
// *.json scan.
const RunLogName = "fss-runs.jsonl"

// RunsKeptPerStudio bounds the run history: older runs of a studio are dropped.
const RunsKeptPerStudio = 50

// RunRecord is one scrape of one studio. See docs/metadata.md.
type RunRecord struct {
	StudioURL       string      `json:"studioUrl"`
	SiteID          string      `json:"siteId,omitempty"`
	Mode            string      `json:"mode"`
	StartedAt       time.Time   `json:"startedAt"`
	DurationSeconds float64     `json:"durationSeconds"`
	Status          string      `json:"status"`
	Reason          string      `json:"reason,omitempty"`
	ExitCode        int         `json:"exitCode"`
	Complete        bool        `json:"complete"`
	StoppedEarly    bool        `json:"stoppedEarly"`
	Fresh           int         `json:"fresh"`
	Stored          int         `json:"stored"`
	Seen            int         `json:"seen"`
	Coverage        *float64    `json:"coverage,omitempty"`
	New             int         `json:"new"`
	Removed         int         `json:"removed"`
	SoftDeleted     int         `json:"softDeleted"`
	Failures        RunFailures `json:"failures"`
	Guards          []string    `json:"guards,omitempty"`
	Filled          FieldCounts `json:"filled"`
}

// RunFailures counts a run's fetch errors by kind.
type RunFailures struct {
	Transport int `json:"transport"`
	Parse     int `json:"parse"`
	Absent    int `json:"absent"`
	Unknown   int `json:"unknown"`
}

// FieldCounts is how many of a run's fresh scenes had each field filled; the
// fill rate is a count over RunRecord.Fresh.
type FieldCounts struct {
	Title       int `json:"title"`
	Date        int `json:"date"`
	Performers  int `json:"performers"`
	Tags        int `json:"tags"`
	Duration    int `json:"duration"`
	Thumbnail   int `json:"thumbnail"`
	Description int `json:"description"`
	Price       int `json:"price"`
}

// Add sums o into c.
func (c *FieldCounts) Add(o FieldCounts) {
	c.Title += o.Title
	c.Date += o.Date
	c.Performers += o.Performers
	c.Tags += o.Tags
	c.Duration += o.Duration
	c.Thumbnail += o.Thumbnail
	c.Description += o.Description
	c.Price += o.Price
}

// Fields lists the counts in a fixed order with their JSON names.
func (c FieldCounts) Fields() []struct {
	Name string
	N    int
} {
	return []struct {
		Name string
		N    int
	}{
		{"title", c.Title}, {"date", c.Date}, {"performers", c.Performers}, {"tags", c.Tags},
		{"duration", c.Duration}, {"thumbnail", c.Thumbnail}, {"description", c.Description}, {"price", c.Price},
	}
}

// runLogMu serialises appenders in this process; the sidecar flock covers
// other processes (a no-op on Windows).
var runLogMu sync.Mutex

func (f *Flat) runLogPath() string { return filepath.Join(f.dir, RunLogName) }

// RecordRun appends one line under a sidecar lock. The first append of a
// process also trims the file to RunsKeptPerStudio per studio, so a long scrape
// pays for one rewrite rather than one per target.
func (f *Flat) RecordRun(key StudioKey, run RunRecord) error {
	run.StudioURL = key.url
	line, err := json.Marshal(run)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return fmt.Errorf("creating output dir: %w", err)
	}
	path := f.runLogPath()

	runLogMu.Lock()
	defer runLogMu.Unlock()
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	f.mu.Lock()
	compact := !f.runsCompacted
	f.runsCompacted = true
	f.mu.Unlock()
	if compact {
		if err := compactRunLog(path); err != nil {
			return err
		}
	}

	fh, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	// A crash mid-write leaves a torn last line; start on a fresh one so the
	// new record is not glued to it.
	if st, err := fh.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := fh.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			line = append([]byte{'\n'}, line...)
		}
	}
	if _, err := fh.Write(append(line, '\n')); err != nil {
		_ = fh.Close()
		return err
	}
	return fh.Close()
}

// Runs reads the run history, oldest first. Unreadable lines are skipped.
func (f *Flat) Runs() ([]RunRecord, error) {
	runs, _, err := readRunLog(f.runLogPath())
	return runs, err
}

func readRunLog(path string) ([]RunRecord, int, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	var runs []RunRecord
	skipped := 0
	sc := bufio.NewScanner(bytes.NewReader(data))
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for sc.Scan() {
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 {
			continue
		}
		var r RunRecord
		if err := json.Unmarshal(b, &r); err != nil {
			skipped++
			continue
		}
		runs = append(runs, r)
	}
	if err := sc.Err(); err != nil && !errors.Is(err, io.EOF) {
		return runs, skipped, err
	}
	return runs, skipped, nil
}

// compactRunLog keeps the newest RunsKeptPerStudio runs of each studio,
// dropping torn lines, and replaces the file atomically. Called under the lock.
func compactRunLog(path string) error {
	runs, skipped, err := readRunLog(path)
	if err != nil {
		return err
	}
	kept := keepNewestPerStudio(runs, RunsKeptPerStudio)
	if len(kept) == len(runs) && skipped == 0 {
		return nil
	}
	var buf bytes.Buffer
	for _, r := range kept {
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return writeFileAtomic(path, buf.Bytes())
}

func keepNewestPerStudio(runs []RunRecord, n int) []RunRecord {
	count := map[string]int{}
	keep := make([]bool, len(runs))
	for i := len(runs) - 1; i >= 0; i-- {
		if count[runs[i].StudioURL] < n {
			count[runs[i].StudioURL]++
			keep[i] = true
		}
	}
	out := make([]RunRecord, 0, len(runs))
	for i, r := range runs {
		if keep[i] {
			out = append(out, r)
		}
	}
	return out
}

func writeFileAtomic(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fss-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, 0o600); err != nil {
		return err
	}
	return os.Rename(name, path)
}
