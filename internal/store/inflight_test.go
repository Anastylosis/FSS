package store

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

type inFlightStore interface {
	MarkInFlight(StudioKey, time.Time) (bool, error)
	ClearInFlight(StudioKey) error
	InFlight(StudioKey) (bool, error)
	InFlightStudios() ([]InFlightMark, error)
}

func testInFlightRoundTrip(t *testing.T, s inFlightStore) {
	t.Helper()
	a, b := KeyFor("https://a.example/"), KeyFor("https://b.example")
	if ok, err := s.InFlight(a); err != nil || ok {
		t.Fatalf("fresh store: %v, %v", ok, err)
	}
	if err := s.ClearInFlight(a); err != nil {
		t.Fatalf("clearing nothing: %v", err)
	}
	first := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, k := range []StudioKey{b, a} {
		if was, err := s.MarkInFlight(k, first); err != nil || was {
			t.Fatalf("first mark: was=%v err=%v", was, err)
		}
	}
	// A second mark reports the first and keeps its time.
	if was, err := s.MarkInFlight(a, first.Add(time.Hour)); err != nil || !was {
		t.Fatalf("second mark: was=%v err=%v", was, err)
	}
	want := []InFlightMark{{"https://a.example", first}, {"https://b.example", first}}
	if got, err := s.InFlightStudios(); err != nil || !slices.Equal(got, want) {
		t.Fatalf("marks = %+v, err %v", got, err)
	}
	if ok, err := s.InFlight(KeyFor("http://a.example")); err != nil || !ok {
		t.Errorf("a: %v, %v", ok, err)
	}
	if err := s.ClearInFlight(a); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.InFlightStudios(); len(got) != 1 || got[0].StudioURL != "https://b.example" {
		t.Errorf("after clearing a: %+v", got)
	}
	if err := s.ClearInFlight(b); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.InFlightStudios(); len(got) != 0 {
		t.Errorf("after clearing both: %+v", got)
	}
}

func TestFlatInFlight(t *testing.T) {
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	testInFlightRoundTrip(t, f)
	if _, err := os.Stat(filepath.Join(dir, InFlightName)); !os.IsNotExist(err) {
		t.Errorf("an emptied mark file stays: %v", err)
	}
}

// Reads and clears on a directory with no marks create nothing: no lock, no
// sidecar, no file.
func TestFlatInFlightReadsCreateNothing(t *testing.T) {
	dir := t.TempDir()
	f := NewFlat(dir, nil)
	key := KeyFor("https://a.example")
	listing := func() []string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		return names
	}
	for name, read := range map[string]func() error{
		"InFlight":        func() error { _, err := f.InFlight(key); return err },
		"InFlightStudios": func() error { _, err := f.InFlightStudios(); return err },
		"ClearInFlight":   func() error { return f.ClearInFlight(key) },
	} {
		if err := read(); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := listing(); len(got) != 0 {
			t.Fatalf("%s created %v", name, got)
		}
	}
	// A directory that does not exist stays missing too.
	missing := filepath.Join(dir, "out")
	g := NewFlat(missing, nil)
	if _, err := g.InFlightStudios(); err != nil {
		t.Fatal(err)
	}
	if err := g.ClearInFlight(key); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(missing); !os.IsNotExist(err) {
		t.Errorf("reads made %s: %v", missing, err)
	}
}

func TestSQLiteInFlight(t *testing.T) {
	s := newTestDB(t)
	versionBefore := count(t, s, `SELECT MAX(version) FROM schema_version`)
	testReadsCreateNoTable := func() {
		t.Helper()
		_, _ = s.InFlight(KeyFor("https://a.example"))
		_, _ = s.InFlightStudios()
		_ = s.ClearInFlight(KeyFor("https://a.example"))
		if n := count(t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name='scrapes_in_flight'`); n != 0 {
			t.Fatal("a read or clear created scrapes_in_flight")
		}
	}
	testReadsCreateNoTable()
	testInFlightRoundTrip(t, s)
	if v := count(t, s, `SELECT MAX(version) FROM schema_version`); v != versionBefore || v != 13 {
		t.Errorf("schema version %d -> %d: the mark must not need a migration", versionBefore, v)
	}
	if missing, err := s.MissingTables(); err != nil || len(missing) != 0 {
		t.Errorf("missing = %v, err %v", missing, err)
	}
}

// A process killed between mark and clear leaves the mark for the next one.
func TestInFlightSurvivesAKill(t *testing.T) {
	key := KeyFor("https://killed.example")
	at := time.Date(2026, 12, 8, 1, 2, 3, 0, time.UTC)

	path := filepath.Join(t.TempDir(), "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.MarkInFlight(key, at); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	again, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = again.Close() }()
	if ok, err := again.InFlight(key); err != nil || !ok {
		t.Errorf("sqlite after reopen: %v, %v", ok, err)
	}

	dir := t.TempDir()
	if _, err := NewFlat(dir, nil).MarkInFlight(key, at); err != nil {
		t.Fatal(err)
	}
	if got, err := NewFlat(dir, nil).InFlightStudios(); err != nil || len(got) != 1 || !got[0].Since.Equal(at) {
		t.Errorf("flat after reopen: %+v, %v", got, err)
	}
}

// Two scrapes of different studios marking and clearing at once keep each
// other's marks.
func TestFlatInFlightConcurrentStudios(t *testing.T) {
	dir := t.TempDir()
	const n = 16
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			// Separate values, as separate processes would have.
			f := NewFlat(dir, nil)
			key := KeyFor(fmt.Sprintf("https://s%d.example", i))
			if _, err := f.MarkInFlight(key, time.Now()); err != nil {
				t.Error(err)
			}
			if i%2 == 0 {
				if err := f.ClearInFlight(key); err != nil {
					t.Error(err)
				}
			}
		}(i)
	}
	wg.Wait()
	got, err := NewFlat(dir, nil).InFlightStudios()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != n/2 {
		t.Fatalf("%d marks, want %d: %+v", len(got), n/2, got)
	}
	for _, m := range got {
		var i int
		if _, err := fmt.Sscanf(m.StudioURL, "https://s%d.example", &i); err != nil || i%2 == 0 {
			t.Errorf("unexpected mark %s", m.StudioURL)
		}
	}
}

func TestForgetClearsInFlight(t *testing.T) {
	key := KeyFor("https://f.example")
	s := newTestDB(t)
	if err := s.Forget(key); err != nil {
		t.Fatal(err)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name='scrapes_in_flight'`); n != 0 {
		t.Error("forget created scrapes_in_flight")
	}
	if _, err := s.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := s.Forget(key); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.InFlight(key); ok {
		t.Error("sqlite: the mark outlived forget")
	}

	dir := t.TempDir()
	f := NewFlat(dir, nil)
	if err := f.Forget(key); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{InFlightName, InFlightName + ".lock"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("forget made %s", name)
		}
	}
	if _, err := f.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := f.Forget(key); err != nil {
		t.Fatal(err)
	}
	if ok, _ := f.InFlight(key); ok {
		t.Error("flat: the mark outlived forget")
	}
}

// A restore clears a mark made while the studio was absent, and sets the
// forgotten studio's own mark again only when fn asks for it.
func TestRestoreSetsTheMarkItWasGiven(t *testing.T) {
	scenes := []models.Scene{{ID: "1", SiteID: "x", Title: "t", URL: "u", ScrapedAt: time.Now().UTC()}}
	since := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name    string
		carried bool
	}{{"unmarked entry", false}, {"marked entry", true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestDB(t)
			key := KeyFor("https://r.example")
			if _, err := s.MarkInFlight(key, time.Now()); err != nil {
				t.Fatal(err)
			}
			err := s.Restore(key, func(tx *RestoreTx) error {
				if err := tx.Save(key, scenes); err != nil {
					return err
				}
				if tc.carried {
					return tx.MarkInFlight(since)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			marks, _ := s.InFlightStudios()
			switch {
			case tc.carried && (len(marks) != 1 || !marks[0].Since.Equal(since)):
				t.Errorf("marks = %+v, want the trashed one at %v", marks, since)
			case !tc.carried && len(marks) != 0:
				t.Errorf("the mark made after the forget outlived the restore: %+v", marks)
			}
		})
	}
}

// A restore that fails after fn set the mark leaves none behind.
func TestRestoreRollsTheMarkBack(t *testing.T) {
	s := newTestDB(t)
	key := KeyFor("https://r.example")
	err := s.Restore(key, func(tx *RestoreTx) error {
		if err := tx.MarkInFlight(time.Now()); err != nil {
			return err
		}
		return fmt.Errorf("boom")
	})
	if err == nil {
		t.Fatal("restore succeeded")
	}
	if ok, _ := s.InFlight(key); ok {
		t.Error("a rolled-back restore left a mark")
	}
	if n := count(t, s, `SELECT COUNT(*) FROM sqlite_master WHERE name='scrapes_in_flight'`); n != 0 {
		t.Error("a rolled-back restore left the table")
	}
}

func TestStudioByKey(t *testing.T) {
	s := newTestDB(t)
	key := KeyFor("https://k.example/")
	if got, err := s.Studio(key); err != nil || got != nil {
		t.Fatalf("absent: %+v, %v", got, err)
	}
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := s.UpsertStudio(key, models.Studio{SiteID: "k", Name: "Kay", AddedAt: at, LastScrapedAt: &at}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Studio(KeyFor("http://k.example"))
	if err != nil || got == nil || got.Name != "Kay" || got.URL != "https://k.example" || got.LastScrapedAt == nil || !got.LastScrapedAt.Equal(at) {
		t.Errorf("present: %+v, %v", got, err)
	}
	if got, err := NewFlat(t.TempDir(), nil).Studio(key); err != nil || got != nil {
		t.Errorf("flat: %+v, %v", got, err)
	}
}

// A released database migrates and takes a mark at schema 13 without a
// migration: the table is not an expected one, the schema version stays 13,
// and every read path runs on the database with the table and without it. A
// build older than this one is not run here; that it opens such a database
// rests on it checking only schema_version and its own expectedTables.
func TestInFlightOnAMigratedFixture(t *testing.T) {
	path := copyFixture(t, 11)
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	key := KeyFor("https://fixture.example")
	other := KeyFor("https://other.example")
	readPaths := func(t *testing.T, s *SQLite, wantMarked bool) {
		t.Helper()
		if v := count(t, s, `SELECT MAX(version) FROM schema_version`); v != 13 {
			t.Errorf("schema version %d, want 13", v)
		}
		if missing, err := s.MissingTables(); err != nil || len(missing) != 0 {
			t.Errorf("missing tables %v, err %v", missing, err)
		}
		if ok, err := s.InFlight(key); err != nil || ok != wantMarked {
			t.Errorf("InFlight = %v, %v; want %v", ok, err, wantMarked)
		}
		if marks, err := s.InFlightStudios(); err != nil || (len(marks) > 0) != wantMarked {
			t.Errorf("InFlightStudios = %+v, %v; want marked %v", marks, err, wantMarked)
		}
		keys, err := s.StoredKeys()
		if err != nil {
			t.Fatalf("StoredKeys: %v", err)
		}
		for _, k := range append(keys, key, other) {
			if _, err := s.Footprint(k); err != nil {
				t.Errorf("Footprint(%s): %v", k, err)
			}
			if _, err := s.Fingerprint(k); err != nil {
				t.Errorf("Fingerprint(%s): %v", k, err)
			}
			if _, err := s.StudioRuns(k); err != nil {
				t.Errorf("StudioRuns(%s): %v", k, err)
			}
			if _, err := s.Studio(k); err != nil {
				t.Errorf("Studio(%s): %v", k, err)
			}
		}
		if _, err := s.ListStudios(); err != nil {
			t.Errorf("ListStudios: %v", err)
		}
		if _, err := s.Runs(); err != nil {
			t.Errorf("Runs: %v", err)
		}
		if _, err := s.RunAcks(); err != nil {
			t.Errorf("RunAcks: %v", err)
		}
		if err := s.ClearInFlight(other); err != nil {
			t.Errorf("ClearInFlight: %v", err)
		}
	}
	t.Run("without the table", func(t *testing.T) { readPaths(t, s, false) })
	if _, err := s.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Run("with the table", func(t *testing.T) { readPaths(t, s, true) })
	if slices.Contains(expectedTables, InFlightTable) {
		t.Error("scrapes_in_flight must stay out of expectedTables")
	}
	_ = s.Close()
	again, err := NewSQLite(path)
	if err != nil {
		t.Fatalf("reopening a database with the table: %v", err)
	}
	defer func() { _ = again.Close() }()
	if ok, _ := again.InFlight(key); !ok {
		t.Error("mark lost on reopen")
	}
}
