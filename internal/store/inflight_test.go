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

// Reads and clears on a directory with no marks create nothing, not even the
// directory.
func TestFlatInFlightReadsCreateNothing(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "out")
	f := NewFlat(dir, nil)
	key := KeyFor("https://a.example")
	_, _ = f.InFlight(key)
	_, _ = f.InFlightStudios()
	_ = f.ClearInFlight(key)
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("reads made %s: %v", dir, err)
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

// A restore brings the studio back unmarked, whatever marked it meanwhile.
func TestRestoreClearsInFlight(t *testing.T) {
	s := newTestDB(t)
	key := KeyFor("https://r.example")
	if _, err := s.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	err := s.Restore(key, func(tx *RestoreTx) error {
		return tx.Save(key, []models.Scene{{ID: "1", SiteID: "x", Title: "t", URL: "u", ScrapedAt: time.Now().UTC()}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.InFlight(key); ok {
		t.Error("the mark outlived the restore")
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

// A released database migrates and takes a mark at schema 13. Builds before
// this one open it unchanged: they check only schema_version and their own
// expectedTables, and never read a table they do not know.
func TestInFlightOnAMigratedFixture(t *testing.T) {
	path := copyFixture(t, 11)
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	key := KeyFor("https://fixture.example")
	if _, err := s.MarkInFlight(key, time.Now()); err != nil {
		t.Fatal(err)
	}
	if v := count(t, s, `SELECT MAX(version) FROM schema_version`); v != 13 {
		t.Errorf("schema version %d, want 13", v)
	}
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
