package store

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func TestMigration13AddsDetailMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	key := KeyFor("https://www.example.com")
	sc := models.Scene{ID: "1", SiteID: "x", Title: "T", ScrapedAt: time.Now().UTC()}
	if err := s.Save(key, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	// Turn it back into a version-12 database.
	if _, err := s.db.Exec(`ALTER TABLE scenes DROP COLUMN detail_missing`); err != nil {
		t.Fatal(err)
	}
	setVersion(t, s, 12)
	_ = s.Close()

	if _, err := OpenSQLiteExisting(path); err == nil || !strings.Contains(err.Error(), "upgrade it") {
		t.Fatalf("read-only open of a version-12 database = %v, want a refusal", err)
	}

	s, err = NewSQLite(path)
	if err != nil {
		t.Fatalf("opening a version-12 database: %v", err)
	}
	if v := count(t, s, `SELECT MAX(version) FROM schema_version`); v != 13 {
		t.Errorf("version = %d, want 13", v)
	}
	if n := count(t, s, `SELECT COUNT(*) FROM pragma_table_info('scenes') WHERE name = 'detail_missing'`); n != 1 {
		t.Fatalf("detail_missing column count = %d", n)
	}
	got, err := s.Load(key)
	if err != nil || len(got) != 1 || got[0].DetailMissing {
		t.Fatalf("Load after migration = %+v, %v; want one unmarked scene", got, err)
	}

	// Idempotent: replaying it over an existing column is harmless.
	setVersion(t, s, 12)
	if err := s.migrate(); err != nil {
		t.Fatalf("re-run: %v", err)
	}
	_ = s.Close()

	r, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatalf("read-only open after migration: %v", err)
	}
	_ = r.Close()
}

// A build that knows fewer migrations than the database has refuses it rather
// than writing rows that would drop the newer columns' meaning.
func TestNewerSchemaIsRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	db, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_version (version) VALUES (?)`, latestSchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()

	want := fmt.Sprintf("version %d but this fss only understands up to %d", latestSchemaVersion+1, latestSchemaVersion)
	if _, err := NewSQLite(path); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("NewSQLite = %v, want %q", err, want)
	}
	if _, err := OpenSQLiteExisting(path); err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("OpenSQLiteExisting = %v, want %q", err, want)
	}
}

func TestContract_DetailMissingRoundTrip(t *testing.T) {
	for _, sf := range storeFactories(t) {
		t.Run(sf.name, func(t *testing.T) {
			s := sf.new(t)
			key := KeyFor(contractURL)
			now := time.Now().UTC().Truncate(time.Second)
			scenes := contractScenes(now)
			scenes[0].DetailMissing = true
			if err := s.Save(key, scenes); err != nil {
				t.Fatal(err)
			}
			got := loadByID(t, s, contractURL)
			if !got["s1"].DetailMissing || got["s2"].DetailMissing {
				t.Fatalf("after save: s1 %v, s2 %v; want true, false", got["s1"].DetailMissing, got["s2"].DetailMissing)
			}

			// The same scene saved complete loses the mark: the hash changed, so
			// SQLite rewrites the row instead of skipping it.
			scenes[0].DetailMissing = false
			if err := s.Save(key, scenes); err != nil {
				t.Fatal(err)
			}
			if loadByID(t, s, contractURL)["s1"].DetailMissing {
				t.Error("mark survived a save of the complete scene")
			}
		})
	}
}

// The mark is hashed only when set, so no stored hash changes and the first
// save after migration 13 rewrites nothing.
func TestHashUnchangedForUnmarkedScene(t *testing.T) {
	ts := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	sc := models.Scene{ID: "1", SiteID: "x", StudioURL: "https://www.example.com", Title: "T", URL: "https://www.example.com/1",
		Date: ts, Performers: []string{"A"}, Tags: []string{"t"}, Duration: 60, ScrapedAt: ts}
	const pinned = "0ef25dc63077342080fd4f3f3ea4ecc71bd894dd1fc80d3e7fa443a49b8518f6"
	if got := sceneContentHash(sc); got != pinned {
		t.Errorf("hash of an unmarked scene = %s, want %s", got, pinned)
	}
	sc.DetailMissing = true
	if sceneContentHash(sc) == pinned {
		t.Error("the mark does not change the hash")
	}
}

// fss before 1.35.0 opens a newer database and rewrites a marked scene as
// complete with the unmarked hash, but knows nothing of detail_missing.
func TestSaveClearsAMarkLeftUnderAMatchingHash(t *testing.T) {
	s, err := NewSQLite(filepath.Join(t.TempDir(), "fss.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	key := KeyFor("https://www.example.com")
	sc := models.Scene{ID: "1", SiteID: "x", Title: "T", ScrapedAt: time.Unix(1700000000, 0).UTC()}
	if err := s.Save(key, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE scenes SET detail_missing = 1`); err != nil {
		t.Fatal(err)
	}

	if err := s.Save(key, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Load(key)
	if err != nil || len(got) != 1 {
		t.Fatalf("Load = %d scenes, %v", len(got), err)
	}
	if got[0].DetailMissing {
		t.Error("a complete scene saved over a stale mark is still marked")
	}
}
