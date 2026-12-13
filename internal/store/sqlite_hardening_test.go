package store

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/models"
)

func TestNewSQLiteCreatesPrivateFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits")
	}
	path := filepath.Join(t.TempDir(), "sub", "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if err := s.Save(KeyFor("https://a.example.com"), []models.Scene{{ID: "1", SiteID: "a", Title: "t", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, path + "-wal", path + "-shm"} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if m := fi.Mode().Perm(); m != 0o600 {
			t.Errorf("%s mode = %o, want 600", filepath.Base(p), m)
		}
	}
}

func TestNewSQLiteLeavesExistingModeAlone(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix permission bits")
	}
	path := filepath.Join(t.TempDir(), "fss.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %o, want 644 untouched", fi.Mode().Perm())
	}
}

func TestSaveRetriesWhileTheDatabaseIsBusy(t *testing.T) {
	oldTimeout, oldBackoff := busyTimeoutMS, saveBackoff
	busyTimeoutMS, saveBackoff = 20, []time.Duration{100 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond, 100 * time.Millisecond}
	defer func() { busyTimeoutMS, saveBackoff = oldTimeout, oldBackoff }()

	s, path := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	other, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(20)")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	other.SetMaxOpenConns(1)
	tx, err := other.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`INSERT INTO studios (url, site_id, added_at) VALUES ('x', 'x', '')`); err != nil {
		t.Fatal(err)
	}
	scenes := []models.Scene{{ID: "1", SiteID: "a", Title: "t", ScrapedAt: time.Now()}}

	// Held past every retry: the error surfaces.
	if err := s.Save(key, scenes); err == nil || !isBusy(err) {
		t.Fatalf("Save under a held lock = %v, want a busy error", err)
	}
	// Released during the retries: the save lands.
	go func() { time.Sleep(150 * time.Millisecond); _ = tx.Rollback() }()
	if err := s.Save(key, scenes); err != nil {
		t.Fatalf("Save after the lock was released: %v", err)
	}
	got, err := s.Load(key)
	if err != nil || len(got) != 1 {
		t.Fatalf("Load = %d scenes, %v", len(got), err)
	}
}

func TestZeroTimesAreStoredAsNull(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	zero := time.Time{}
	sc := models.Scene{ID: "1", SiteID: "a", Title: "t", ScrapedAt: time.Now().UTC(), DeletedAt: &zero, LowestPriceDate: &zero}
	if err := s.Save(key, []models.Scene{sc}); err != nil {
		t.Fatal(err)
	}
	var del, lpd sql.NullString
	if err := s.db.QueryRow(`SELECT deleted_at, lowest_price_date FROM scenes WHERE id = '1'`).Scan(&del, &lpd); err != nil {
		t.Fatal(err)
	}
	if del.Valid || lpd.Valid {
		t.Errorf("stored deleted_at=%v lowest_price_date=%v, want NULL", del, lpd)
	}
	got, err := s.Load(key)
	if err != nil || len(got) != 1 || got[0].DeletedAt != nil || got[0].LowestPriceDate != nil {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	// A legacy row holding a zero timestamp also loads as nil.
	if _, err := s.db.Exec(`UPDATE scenes SET deleted_at = '0001-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Load(key); len(got) != 1 || got[0].DeletedAt != nil {
		t.Errorf("legacy zero deleted_at loaded as %v", got[0].DeletedAt)
	}
}

func TestExportCarriesLastScrapedAndEmptyScenes(t *testing.T) {
	s, _ := openTestSQLite(t)
	dir := t.TempDir()
	never := KeyFor("https://never.example.com")
	if err := s.UpsertStudio(never, models.Studio{SiteID: "n", AddedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	read := func(key StudioKey) (string, models.StudioFile) {
		p := filepath.Join(dir, Slugify(key.String())+".json")
		if err := s.Export("json", p, key); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(p)
		var sf models.StudioFile
		if err := json.Unmarshal(b, &sf); err != nil {
			t.Fatal(err)
		}
		return string(b), sf
	}
	raw, sf := read(never)
	if !strings.Contains(raw, `"scenes": []`) && !strings.Contains(raw, `"scenes":[]`) {
		t.Errorf("empty studio should export scenes as []:\n%s", raw)
	}
	if !sf.ScrapedAt.IsZero() {
		t.Errorf("never-scraped studio exported scrapedAt %v", sf.ScrapedAt)
	}

	key := KeyFor("https://done.example.com")
	last := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := s.UpsertStudio(key, models.Studio{SiteID: "d", AddedAt: last, LastScrapedAt: &last}); err != nil {
		t.Fatal(err)
	}
	if _, sf := read(key); !sf.ScrapedAt.Equal(last) {
		t.Errorf("scrapedAt = %v, want %v", sf.ScrapedAt, last)
	}
}

func TestOpenSQLiteExistingOnABackupLeavesNoSidecars(t *testing.T) {
	s, _ := openTestSQLite(t)
	key := KeyFor("https://a.example.com")
	if err := s.Save(key, []models.Scene{{ID: "1", SiteID: "a", Title: "t", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	cp := filepath.Join(dir, "copy.db")
	if err := s.BackupTo(t.Context(), cp); err != nil {
		t.Fatal(err)
	}
	r, err := OpenSQLiteImmutable(cp)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Load(key); err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("backup directory holds %v", entries)
	}
}

func TestOpenSQLiteExisting(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "no", "fss.db")
	if _, err := OpenSQLiteExisting(missing); err == nil {
		t.Fatal("opened a missing database")
	}
	if _, err := os.Stat(filepath.Dir(missing)); err == nil {
		t.Error("created the directory")
	}

	path := filepath.Join(dir, "fss.db")
	s, err := NewSQLite(path)
	if err != nil {
		t.Fatal(err)
	}
	key := KeyFor("https://a.example.com")
	if err := s.Save(key, []models.Scene{{ID: "1", SiteID: "a", Title: "t", ScrapedAt: time.Now()}}); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()
	entries, _ := os.ReadDir(dir)
	before := len(entries)

	r, err := OpenSQLiteExisting(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Load(key); err != nil || len(got) != 1 {
		t.Fatalf("Load = %d, %v", len(got), err)
	}
	if err := r.Save(key, nil); err == nil {
		t.Error("read-only handle accepted a write")
	}
	_ = r.Close()
	// A read-only handle on a WAL database may leave -wal/-shm; nothing else.
	entries, _ = os.ReadDir(dir)
	n := 0
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), "-wal") && !strings.HasSuffix(e.Name(), "-shm") {
			n++
		}
	}
	if n != before {
		t.Errorf("directory gained files: %v", entries)
	}

	// Older than this build: refused, not migrated.
	db, _ := sql.Open("sqlite", "file:"+path)
	if _, err := db.Exec(`UPDATE schema_version SET version = 3`); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := OpenSQLiteExisting(path); err == nil || !strings.Contains(err.Error(), "upgrade it") {
		t.Errorf("old schema error = %v", err)
	}
	db, _ = sql.Open("sqlite", "file:"+path)
	_, _ = db.Exec(`UPDATE schema_version SET version = 999`)
	_ = db.Close()
	if _, err := OpenSQLiteExisting(path); err == nil || !strings.Contains(err.Error(), "upgrade fss") {
		t.Errorf("new schema error = %v", err)
	}
}
