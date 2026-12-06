package store

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

type ackStore interface {
	AckRuns(StudioKey, RunAck) error
	RunAcks() ([]RunAck, error)
}

func testAckRoundTrip(t *testing.T, s ackStore) {
	t.Helper()
	if got, err := s.RunAcks(); err != nil || len(got) != 0 {
		t.Fatalf("fresh store: %v, %v", got, err)
	}
	at := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC)
	through := at.Add(-time.Hour)
	// KeyFor canonicalises, so a trailing slash lands on the same studio.
	if err := s.AckRuns(KeyFor("https://b.example/"), RunAck{Through: through, At: at, Flags: []string{"b: one", "b: two"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.AckRuns(KeyFor("https://a.example"), RunAck{Through: through, At: at, Flags: []string{"a: one"}}); err != nil {
		t.Fatal(err)
	}
	want := []RunAck{
		{StudioURL: "https://a.example", Through: through, At: at, Flags: []string{"a: one"}},
		{StudioURL: "https://b.example", Through: through, At: at, Flags: []string{"b: one", "b: two"}},
	}
	if got, err := s.RunAcks(); err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("acks = %+v, err %v", got, err)
	}

	later := at.Add(time.Hour)
	if err := s.AckRuns(KeyFor("https://b.example"), RunAck{Through: later, At: later, Flags: []string{"b: three"}}); err != nil {
		t.Fatal(err)
	}
	got, err := s.RunAcks()
	if err != nil || len(got) != 2 || !got[1].Through.Equal(later) || !reflect.DeepEqual(got[1].Flags, []string{"b: three"}) {
		t.Fatalf("a second acknowledgement must replace the first: %+v, err %v", got, err)
	}
}

func TestFlatRunAcks(t *testing.T) {
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	testAckRoundTrip(t, f)

	// A torn line is skipped, not fatal.
	path := filepath.Join(dir, RunAckName)
	fh, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fh.WriteString("{\"studioUrl\":\"https://c.exa")
	_ = fh.Close()
	if got, err := f.RunAcks(); err != nil || len(got) != 2 {
		t.Errorf("torn line: %d acks, err %v", len(got), err)
	}
}

func TestSQLiteRunAcks(t *testing.T) {
	s := newTestDB(t)
	versionBefore := count(t, s, `SELECT MAX(version) FROM schema_version`)
	if n := count(t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name='run_acks'`); n != 0 {
		t.Fatalf("run_acks exists before any acknowledgement")
	}
	testAckRoundTrip(t, s)
	if v := count(t, s, `SELECT MAX(version) FROM schema_version`); v != versionBefore {
		t.Errorf("schema version moved %d -> %d: acknowledging must not need a migration", versionBefore, v)
	}
	if missing, err := s.MissingTables(); err != nil || len(missing) != 0 {
		t.Errorf("missing = %v, err %v", missing, err)
	}
}

// Trimming the run history must not touch acknowledgements.
func TestSQLiteRunAcksSurviveRecordRun(t *testing.T) {
	s := newTestDB(t)
	key := KeyFor("https://x.example")
	if err := s.AckRuns(key, RunAck{Through: time.Now().UTC(), At: time.Now().UTC(), Flags: []string{"x"}}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < RunsKeptPerStudio+3; i++ {
		if err := s.RecordRun(key, sampleRun(i)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := s.RunAcks(); err != nil || len(got) != 1 {
		t.Errorf("acks = %v, err %v", got, err)
	}
}
