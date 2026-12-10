package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func openTestSQLite(t *testing.T) (*SQLite, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, path
}

func TestForgottenNoteIsClearedWhenTheStudioIsStoredAgain(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	at := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	if m, err := s.Forgotten(); err != nil || len(m) != 0 {
		t.Fatalf("before any forget: %v, %v", m, err)
	}
	rec := ForgottenRecord{At: at, Trash: "20261206T100000Z", Files: []ForgottenFile{{Name: "a.json", SHA256: "ab"}}}
	if err := s.ForgetRecorded(key, rec); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Forgotten(); !reflect.DeepEqual(m[key.String()], rec) {
		t.Fatalf("Forgotten = %+v", m)
	}
	if err := s.UpsertStudio(key, models.Studio{SiteID: "a", Name: "A", AddedAt: at}); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Forgotten(); len(m) != 0 {
		t.Errorf("the note outlived the studio row: %v", m)
	}
}

// A table from the earlier, unreleased shape reads as empty and is replaced
// by the next forget.
func TestForgottenTableOfAnOlderShape(t *testing.T) {
	s, _ := openTestSQLite(t)
	if _, err := s.db.Exec(`CREATE TABLE forgotten_studios (studio_url TEXT PRIMARY KEY, forgotten_at TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`INSERT INTO forgotten_studios VALUES ('https://old.example.com', '2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Forgotten(); err != nil || len(m) != 0 {
		t.Fatalf("old shape read as %v, %v", m, err)
	}
	key := KeyFor("https://a.example.com")
	if err := s.UpsertStudio(key, models.Studio{SiteID: "a", AddedAt: time.Now()}); err != nil {
		t.Fatalf("clearing a record in the old shape: %v", err)
	}
	if err := s.ForgetRecorded(key, ForgottenRecord{At: time.Now(), Trash: "T"}); err != nil {
		t.Fatal(err)
	}
	if m, err := s.Forgotten(); err != nil || len(m) != 1 || m[key.String()].Trash != "T" {
		t.Errorf("after a forget: %+v, %v", m, err)
	}
}

// The record is written in the delete's transaction: a delete that fails
// leaves no record, and a record that cannot be written undoes the delete.
func TestForgetRecordedIsOneTransaction(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	if err := s.Save(key, []models.Scene{{ID: "1", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	// A view of the name makes the CREATE TABLE fail.
	if _, err := s.db.Exec(`CREATE VIEW forgotten_studios AS SELECT 1 AS x`); err != nil {
		t.Fatal(err)
	}
	if err := s.ForgetRecorded(key, ForgottenRecord{At: time.Now(), Trash: "T"}); err == nil {
		t.Fatal("the forget succeeded without its record")
	}
	if fp, _ := s.Footprint(key); fp.Scenes != 1 {
		t.Errorf("the delete went through without its record: %+v", fp)
	}
}

// A restore that fails part-way, or finds the studio present, writes nothing.
func TestRestoreIsAllOrNothing(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	if err := s.ForgetRecorded(key, ForgottenRecord{At: time.Now(), Trash: "T"}); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := s.Restore(key, func(tx *RestoreTx) error {
		if err := tx.UpsertStudio(key, models.Studio{SiteID: "a", AddedAt: time.Now()}); err != nil {
			return err
		}
		if err := tx.Save(key, []models.Scene{{ID: "1", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
			return err
		}
		if _, err := tx.MergeRuns([]RunRecord{{StudioURL: key.String(), StartedAt: time.Now(), Status: "ok"}}); err != nil {
			return err
		}
		if err := tx.RestoreAck(RunAck{Through: time.Now(), At: time.Now()}); err != nil {
			return err
		}
		if err := tx.ClearForgotten(); err != nil {
			return err
		}
		if got, err := tx.Load(key); err != nil || len(got) != 1 {
			t.Errorf("Load inside the transaction: %v, %v", got, err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Restore = %v", err)
	}
	if fp, _ := s.Footprint(key); fp.Present() {
		t.Errorf("a failed restore left %+v", fp)
	}
	if acks, _ := s.RunAcks(); len(acks) != 0 {
		t.Errorf("a failed restore left acks %+v", acks)
	}
	if m, _ := s.Forgotten(); m[key.String()].Trash != "T" {
		t.Errorf("a failed restore changed the record: %+v", m)
	}
	if err := s.Save(key, []models.Scene{{ID: "2", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := s.Restore(key, func(*RestoreTx) error { called = true; return nil }); !errors.Is(err, ErrStudioPresent) || called {
		t.Errorf("restore over a present studio: %v, called %v", err, called)
	}
	if err := s.Restore(key, nil); !errors.Is(err, ErrStudioPresent) {
		t.Error(err)
	}
	other := KeyFor("https://b.example.com")
	if err := s.Restore(other, func(tx *RestoreTx) error { return tx.Save(key, nil) }); err == nil {
		t.Error("a restore wrote another studio")
	}
}

// Vacuum lowers the busy timeout for its checkpoint and puts it back on every
// path, so the pooled connection keeps waiting the usual 60 s afterwards.
func TestVacuumRestoresTheBusyTimeout(t *testing.T) {
	s, path := openTestSQLite(t)
	if err := s.Save(KeyFor("https://a.example.com"), []models.Scene{{ID: "1", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	busyTimeout := func() int {
		var n int
		if err := s.db.QueryRow(`PRAGMA busy_timeout`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	const normal = 60000
	if got := busyTimeout(); got != normal {
		t.Fatalf("busy timeout before = %d", got)
	}
	if err := s.Vacuum(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := busyTimeout(); got != normal {
		t.Errorf("after a clean vacuum: %d", got)
	}

	rd, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := rd.Begin()
	if err != nil {
		t.Fatal(err)
	}
	var n int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM scenes`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if err := s.Vacuum(context.Background()); !errors.Is(err, ErrCheckpointBusy) {
		t.Errorf("vacuum with a reader: %v", err)
	}
	_ = tx.Rollback()
	_ = rd.Close()
	if got := busyTimeout(); got != normal {
		t.Errorf("after a busy checkpoint: %d", got)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.Vacuum(ctx); err == nil {
		t.Error("a cancelled vacuum succeeded")
	}
	if got := busyTimeout(); got != normal {
		t.Errorf("after a cancelled vacuum: %d", got)
	}
}

func TestForgottenNoteIsClearedBySave(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	rec := ForgottenRecord{At: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC), Trash: "t", Files: []ForgottenFile{{Name: "a.json", SHA256: "ab"}}}
	if err := s.ForgetRecorded(key, rec); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(key, nil); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Forgotten(); len(m) != 1 {
		t.Fatalf("a save of no scenes cleared the record: %v", m)
	}
	sc := models.Scene{ID: "1", SiteID: "a", StudioURL: key.String(), Title: "t", URL: "https://a.example.com/1", ScrapedAt: time.Now().UTC()}
	if err := s.Save(key, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Forgotten(); len(m) != 0 {
		t.Errorf("scenes were stored but the forgotten record stayed: %v", m)
	}
}

func TestSaveWithoutForgottenTable(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	sc := models.Scene{ID: "1", SiteID: "a", StudioURL: key.String(), Title: "t", URL: "https://a.example.com/1", ScrapedAt: time.Now().UTC()}
	if err := s.Save(key, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
}

// A failed clear must not leave the studio row written.
func TestUpsertStudioIsOneTransaction(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	if err := s.ForgetRecorded(key, ForgottenRecord{At: time.Now(), Trash: "t"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`CREATE TRIGGER no_clear BEFORE DELETE ON forgotten_studios BEGIN SELECT RAISE(ABORT, 'no'); END`); err != nil {
		t.Fatal(err)
	}
	err := s.UpsertStudio(key, models.Studio{SiteID: "a", Name: "A", AddedAt: time.Now()})
	if err == nil {
		t.Fatal("the failed clear was not reported")
	}
	if studios, _ := s.ListStudios(); len(studios) != 0 {
		t.Errorf("the studio row was written despite the error: %+v", studios)
	}
}

// A forgotten_studios table of a foreign shape never stops a save or an import.
func TestForeignForgottenTableDoesNotFailASave(t *testing.T) {
	s, _ := openTestSQLite(t)
	if _, err := s.db.Exec(`CREATE TABLE forgotten_studios(url, at)`); err != nil {
		t.Fatal(err)
	}
	key := KeyFor("https://a.example.com")
	if err := s.Save(key, []models.Scene{{ID: "1", SiteID: "a", Title: "t", URL: "u", ScrapedAt: time.Now()}}); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.UpsertStudio(key, models.Studio{SiteID: "a", Name: "A", AddedAt: time.Now()}); err != nil {
		t.Fatalf("UpsertStudio: %v", err)
	}
	if fp, _ := s.Footprint(key); fp.Scenes != 1 || fp.Studio == nil {
		t.Errorf("not saved: %+v", fp)
	}
}
