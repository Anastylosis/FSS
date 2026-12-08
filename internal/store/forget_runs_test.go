package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

type runMerger interface {
	Store
	StudioRuns(StudioKey) ([]RunRecord, error)
	MergeRuns(StudioKey, []RunRecord) (int, error)
}

func TestMergeRunsOrdersByStartedAtAndDedupes(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	run := func(day int, status string) RunRecord {
		return RunRecord{Mode: "full", Status: status, StartedAt: base.AddDate(0, 0, day)}
	}
	for _, sf := range storeFactories(t) {
		t.Run(sf.name, func(t *testing.T) {
			s := sf.new(t).(runMerger)
			k, other := KeyFor("https://a.example.com"), KeyFor("https://b.example.com")
			for _, r := range []struct {
				key StudioKey
				run RunRecord
			}{{k, run(5, "new")}, {other, run(3, "other")}, {k, run(6, "newer")}} {
				if err := s.RecordRun(r.key, r.run); err != nil {
					t.Fatal(err)
				}
			}
			// Older runs, one of them a duplicate of a stored StartedAt.
			n, err := s.MergeRuns(k, []RunRecord{run(1, "old"), run(5, "dup"), run(2, "older")})
			if err != nil || n != 2 {
				t.Fatalf("added %d, %v", n, err)
			}
			got, err := s.StudioRuns(k)
			if err != nil || len(got) != 4 {
				t.Fatalf("runs = %+v, %v", got, err)
			}
			for i, want := range []string{"old", "older", "new", "newer"} {
				if got[i].Status != want || got[i].StudioURL != k.String() {
					t.Errorf("run %d = %+v, want %s", i, got[i], want)
				}
			}
			if o, _ := s.StudioRuns(other); len(o) != 1 || o[0].Status != "other" {
				t.Errorf("the other studio's runs = %+v", o)
			}
			if n, err := s.MergeRuns(k, []RunRecord{run(1, "old")}); err != nil || n != 0 {
				t.Errorf("merging again added %d, %v", n, err)
			}
		})
	}
}

func TestMergeRunsKeepsRunsThatShareASecond(t *testing.T) {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, sf := range storeFactories(t) {
		t.Run(sf.name, func(t *testing.T) {
			s := sf.new(t).(runMerger)
			k := KeyFor("https://a.example.com")
			twice := []RunRecord{{Mode: "full", Status: "ok", StartedAt: at}, {Mode: "incremental", Status: "ok", StartedAt: at}}
			if n, err := s.MergeRuns(k, twice); err != nil || n != 2 {
				t.Fatalf("added %d, %v", n, err)
			}
			if n, err := s.MergeRuns(k, twice); err != nil || n != 0 {
				t.Errorf("again: added %d, %v", n, err)
			}
			if got, _ := s.StudioRuns(k); len(got) != 2 {
				t.Errorf("runs = %+v", got)
			}
		})
	}
}

func TestMergeRunsKeepsTheNewest(t *testing.T) {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, sf := range storeFactories(t) {
		t.Run(sf.name, func(t *testing.T) {
			s := sf.new(t).(runMerger)
			k := KeyFor("https://a.example.com")
			var add []RunRecord
			for i := 0; i < RunsKeptPerStudio+5; i++ {
				add = append(add, RunRecord{Mode: "full", Status: "ok", StartedAt: base.Add(time.Duration(i) * time.Hour)})
			}
			if _, err := s.MergeRuns(k, add); err != nil {
				t.Fatal(err)
			}
			got, _ := s.StudioRuns(k)
			if len(got) != RunsKeptPerStudio || !got[len(got)-1].StartedAt.Equal(add[len(add)-1].StartedAt) {
				t.Errorf("kept %d runs, last %v", len(got), got[len(got)-1].StartedAt)
			}
		})
	}
}

func TestSQLiteFingerprintCoversRunHistory(t *testing.T) {
	s, err := NewSQLite(filepath.Join(t.TempDir(), "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	k := KeyFor("https://a.example.com")
	before, err := s.Fingerprint(k)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordRun(k, RunRecord{Mode: "full", Status: "ok", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	after, _ := s.Fingerprint(k)
	if before == after {
		t.Error("recording a run did not change the fingerprint")
	}
}

func TestBackupToCancelledLeavesNoCopy(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSQLite(filepath.Join(dir, "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	dst := filepath.Join(dir, "copy.db")
	if err := s.BackupTo(ctx, dst); err == nil {
		t.Error("a cancelled copy succeeded")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("a partial copy was left: %v", err)
	}
	if err := s.BackupTo(context.Background(), dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dst); err != nil {
		t.Error(err)
	}
}

// The copy exists when the failure comes, so this is the cleanup path.
func TestBackupToRemovesACopyThatFailsToSync(t *testing.T) {
	dir := t.TempDir()
	s, err := NewSQLite(filepath.Join(dir, "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	dst := filepath.Join(dir, "copy.db")
	old := syncFile
	t.Cleanup(func() { syncFile = old })
	syncFile = func(*os.File) error {
		if _, err := os.Stat(dst); err != nil {
			t.Errorf("the copy did not exist when the sync failed: %v", err)
		}
		return errors.New("disk full")
	}
	if err := s.BackupTo(context.Background(), dst); err == nil {
		t.Fatal("a copy whose sync failed succeeded")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("a partial copy was left: %v", err)
	}
}

// A reader on an old snapshot keeps the log from being folded back: the
// checkpoint says so at once instead of waiting out the busy timeout.
func TestVacuumReportsABusyCheckpoint(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Save(KeyFor("https://a.example.com"), []models.Scene{{ID: "1", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	rd, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rd.Close() }()
	tx, err := rd.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM scenes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = s.Vacuum(context.Background())
	if !errors.Is(err, ErrCheckpointBusy) {
		t.Errorf("Vacuum with a reader = %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("Vacuum waited %v", d)
	}
	_ = tx.Rollback()
	if err := s.Vacuum(context.Background()); err != nil {
		t.Errorf("Vacuum without a reader: %v", err)
	}
}

// The files go before the run history, so a studio that is still on disk still
// has its runs, and restore (which sees the files) keeps merging them.
func TestFlatForgetKeepsTheRunsWhenAFileCannotBeRemoved(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a directory that refuses removals")
	}
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	key := KeyFor("https://a.example.com")
	if err := f.Save(key, []models.Scene{{ID: "1", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	if err := f.RecordRun(key, RunRecord{Mode: "full", Status: "ok", StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	err := f.Forget(key)
	_ = os.Chmod(dir, 0o700)
	if err == nil {
		t.Fatal("Forget succeeded in a read-only directory")
	}
	runs, err := f.Runs()
	if err != nil || len(runs) != 1 {
		t.Errorf("runs after a failed Forget: %v, %v", runs, err)
	}
	if files, _ := f.StudioFiles(key); len(files) != 1 {
		t.Errorf("files after a failed Forget: %v", files)
	}
}
