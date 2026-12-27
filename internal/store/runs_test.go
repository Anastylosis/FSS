package store

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

func sampleRun(i int) RunRecord {
	cov := 0.75
	return RunRecord{
		SiteID: "site", Mode: "refresh", StartedAt: time.Date(2026, 1, 2, 3, 4, i%60, 0, time.UTC),
		DurationSeconds: 1.5, Status: "refused", Reason: "field_churn", ExitCode: 2, Complete: true,
		Fresh: 40 + i, Stored: 40, Seen: 30, Coverage: &cov, New: 10, Removed: 1, SoftDeleted: 2,
		Failures: RunFailures{Transport: 1, Parse: 2, Absent: 3, Unknown: 4},
		Guards:   []string{"coverage_collapse", "all_new"},
		Filled:   FieldCounts{Title: 1, Date: 2, Performers: 3, Tags: 4, Duration: 5, Thumbnail: 6, Description: 7, Price: 8},
	}
}

func TestMigration12AddsScrapeRuns(t *testing.T) {
	s := newTestDB(t)
	if _, err := s.db.Exec(`DROP TABLE scrape_runs`); err != nil {
		t.Fatal(err)
	}
	setVersion(t, s, 11)
	if missing, _ := s.MissingTables(); !reflect.DeepEqual(missing, []string{"scrape_runs"}) {
		t.Fatalf("precondition: missing = %v", missing)
	}
	if err := s.migrate(); err != nil {
		t.Fatal(err)
	}
	if missing, err := s.MissingTables(); err != nil || len(missing) != 0 {
		t.Fatalf("after migration 12: missing = %v, err %v", missing, err)
	}
	if v := count(t, s, `SELECT MAX(version) FROM schema_version`); v != latestSchemaVersion {
		t.Errorf("version = %d", v)
	}
	// Idempotent: replaying it over an existing table is harmless.
	if err := s.RecordRun(KeyFor("https://x.example"), sampleRun(0)); err != nil {
		t.Fatal(err)
	}
	setVersion(t, s, 11)
	if err := s.migrate(); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM scrape_runs`); n != 1 {
		t.Errorf("re-run lost rows: %d", n)
	}
}

func TestSQLiteRunsRoundTripAndRetention(t *testing.T) {
	s := newTestDB(t)
	a, b := KeyFor("HTTP://A.example/"), KeyFor("https://b.example")
	for i := 0; i < RunsKeptPerStudio+5; i++ {
		if err := s.RecordRun(a, sampleRun(i)); err != nil {
			t.Fatal(err)
		}
	}
	plain := RunRecord{Mode: "incremental", Status: "saved", StartedAt: time.Date(2026, 1, 3, 0, 0, 0, 0, time.UTC)}
	if err := s.RecordRun(b, plain); err != nil {
		t.Fatal(err)
	}
	runs, err := s.Runs()
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != RunsKeptPerStudio+1 {
		t.Fatalf("%d runs, want %d", len(runs), RunsKeptPerStudio+1)
	}
	want := sampleRun(5)
	want.StudioURL = a.String()
	if !reflect.DeepEqual(runs[0], want) {
		t.Errorf("oldest kept run:\n got %+v\nwant %+v", runs[0], want)
	}
	plain.StudioURL = b.String()
	if !reflect.DeepEqual(runs[len(runs)-1], plain) {
		t.Errorf("plain run: got %+v", runs[len(runs)-1])
	}
}

func TestFlatRunLogAppendAndRetention(t *testing.T) {
	dir := t.TempDir()
	key := KeyFor("https://a.example")
	f := NewFlat(dir, nil)
	for i := 0; i < RunsKeptPerStudio+5; i++ {
		if err := f.RecordRun(key, sampleRun(i)); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := f.Runs()
	if err != nil || len(runs) != RunsKeptPerStudio+5 {
		t.Fatalf("one process appends without trimming: %d runs, err %v", len(runs), err)
	}
	want := sampleRun(0)
	want.StudioURL = key.String()
	if !reflect.DeepEqual(runs[0], want) {
		t.Errorf("round trip:\n got %+v\nwant %+v", runs[0], want)
	}

	// The next process trims before its first append.
	if err := NewFlat(dir, nil).RecordRun(key, sampleRun(99)); err != nil {
		t.Fatal(err)
	}
	runs, _ = f.Runs()
	if len(runs) != RunsKeptPerStudio+1 || runs[0].Fresh != sampleRun(5).Fresh {
		t.Errorf("after trim: %d runs, oldest fresh %d", len(runs), runs[0].Fresh)
	}
	for _, e := range []string{"fss-runs.jsonl", "fss-runs.jsonl.lock"} {
		if _, err := os.Stat(filepath.Join(dir, e)); err != nil {
			t.Error(err)
		}
	}
}

func TestFlatRunLogSurvivesATornLine(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, RunLogName), []byte(`{"studioUrl":"https://a.example","mo`), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewFlat(dir, nil)
	f.runsCompacted = true // keep the torn line, as a concurrent process would
	if err := f.RecordRun(KeyFor("https://a.example"), sampleRun(1)); err != nil {
		t.Fatal(err)
	}
	runs, err := f.Runs()
	if err != nil || len(runs) != 1 || runs[0].Fresh != sampleRun(1).Fresh {
		t.Fatalf("runs = %+v, err %v", runs, err)
	}
	// Compaction drops it for good.
	if err := NewFlat(dir, nil).RecordRun(KeyFor("https://a.example"), sampleRun(2)); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(dir, RunLogName))
	if n := len(splitLines(data)); n != 2 {
		t.Errorf("%d lines after compaction:\n%s", n, data)
	}
}

func splitLines(b []byte) []string {
	var out []string
	start := 0
	for i, c := range b {
		if c == '\n' {
			out = append(out, string(b[start:i]))
			start = i + 1
		}
	}
	return out
}

func TestFlatRunLogConcurrentAppends(t *testing.T) {
	dir := t.TempDir()
	const writers, each = 8, 20
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			f := NewFlat(dir, nil)
			key := KeyFor(fmt.Sprintf("https://w%d.example", w))
			for i := 0; i < each; i++ {
				if err := f.RecordRun(key, sampleRun(i)); err != nil {
					t.Error(err)
				}
			}
		}(w)
	}
	wg.Wait()
	assertRunLines(t, dir, writers*each)
}

func assertRunLines(t *testing.T, dir string, want int) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, RunLogName))
	if err != nil {
		t.Fatal(err)
	}
	runs, skipped, err := readRunLog(filepath.Join(dir, RunLogName))
	if err != nil || skipped != 0 || len(runs) != want || len(splitLines(data)) != want {
		t.Errorf("%d runs, %d torn, %d lines, err %v; want %d intact", len(runs), skipped, len(splitLines(data)), err, want)
	}
}

// Separate processes share only the flock, which is what this exercises.
func TestFlatRunLogConcurrentProcesses(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory lock on Windows")
	}
	if dir := os.Getenv("FSS_RUNLOG_HELPER_DIR"); dir != "" {
		f := NewFlat(dir, nil)
		key := KeyFor("https://p" + os.Getenv("FSS_RUNLOG_HELPER_ID") + ".example")
		for i := 0; i < 25; i++ {
			if err := f.RecordRun(key, sampleRun(i)); err != nil {
				t.Fatal(err)
			}
		}
		return
	}
	dir := t.TempDir()
	const procs = 4
	cmds := make([]*exec.Cmd, procs)
	for p := range cmds {
		c := exec.Command(os.Args[0], "-test.run=^TestFlatRunLogConcurrentProcesses$")
		c.Env = append(os.Environ(), "FSS_RUNLOG_HELPER_DIR="+dir, "FSS_RUNLOG_HELPER_ID="+strconv.Itoa(p))
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		cmds[p] = c
	}
	for _, c := range cmds {
		if err := c.Wait(); err != nil {
			t.Fatal(err)
		}
	}
	assertRunLines(t, dir, procs*25)
}

// The run log is read by jq and scripts, so its field names are pinned here
// rather than only round-tripped through the struct.
func TestRunLogLineFormat(t *testing.T) {
	dir := t.TempDir()
	if err := NewFlat(dir, nil).RecordRun(KeyFor("https://A.example/"), sampleRun(1)); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, RunLogName))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"studioUrl":"https://a.example","siteId":"site","mode":"refresh","startedAt":"2026-01-02T03:04:01Z",` +
		`"durationSeconds":1.5,"status":"refused","reason":"field_churn","exitCode":2,"complete":true,"stoppedEarly":false,` +
		`"fresh":41,"stored":40,"seen":30,"coverage":0.75,"new":10,"removed":1,"softDeleted":2,` +
		`"failures":{"transport":1,"parse":2,"absent":3,"unknown":4},"guards":["coverage_collapse","all_new"],` +
		`"filled":{"title":1,"date":2,"performers":3,"tags":4,"duration":5,"thumbnail":6,"description":7,"price":8}}` + "\n"
	if string(data) != want {
		t.Errorf("line:\n got %s\nwant %s", data, want)
	}
}

// LastRuns reads, in one query and keyed by stored studio URL, each studio's
// latest run that did not end with the skipped status, and the status of its
// latest run of any kind.
func TestSQLiteLastRuns(t *testing.T) {
	s := newTestDB(t)
	at := func(m int) time.Time { return time.Date(2026, 12, 1, 0, m, 0, 0, time.UTC) }
	for _, r := range []struct {
		url    string
		min    int
		status string
	}{
		{"https://a.example/s", 1, "failed"},
		{"https://a.example/s", 5, "saved"},
		{"https://b.example/s", 2, "partial"},
		{"https://b.example/s", 9, "interrupted"},
		{"https://c.example/s", 3, "interrupted"},
	} {
		run := sampleRun(0)
		run.StartedAt, run.Status = at(r.min), r.status
		if err := s.RecordRun(KeyFor(r.url), run); err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.LastRuns("interrupted")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]LastRun{
		"https://a.example/s": {Started: at(5), Status: "saved", Latest: "saved"},
		"https://b.example/s": {Started: at(2), Status: "partial", Latest: "interrupted"},
		"https://c.example/s": {Latest: "interrupted"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}
