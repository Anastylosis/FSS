package cmd

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

func TestReadCommandsLeaveACurrentDatabaseAlone(t *testing.T) {
	prev := egressURL
	t.Cleanup(func() { egressURL = prev })
	egressURL = "http://127.0.0.1:1/zen"

	dir := t.TempDir()
	path := filepath.Join(dir, "fss.db")
	seedForgetDB(t, path)
	lock := path + ".migrate.lock"
	_ = os.Remove(lock)
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := dirListing(t, dir); !slices.Equal(got, []string{"fss.db"}) {
		t.Fatalf("setup left %v", got)
	}
	c := &config.Config{DB: &path, OutDir: t.TempDir()}

	for name, run := range map[string]func(t *testing.T){
		"list-studios": func(t *testing.T) {
			if _, err := listStudiosCore(context.Background(), c, listStudiosOpts{db: &path}); err != nil {
				t.Fatal(err)
			}
		},
		"doctor": func(t *testing.T) { doctorCore(context.Background(), c, doctorOpts{w: io.Discard}) },
		"scene source": func(t *testing.T) {
			if _, _, err := loadScenesFromDB(path); err != nil {
				t.Fatal(err)
			}
		},
		"creators": func(t *testing.T) { studioLastScraped(c) },
	} {
		t.Run(name, func(t *testing.T) {
			run(t)
			if _, err := os.Stat(lock); err == nil {
				t.Error("a read command left a .migrate.lock")
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Error("the database file changed")
			}
			if names := dirListing(t, dir); !slices.Equal(names, []string{"fss.db"}) {
				t.Errorf("directory after a read = %v, want only fss.db", names)
			}
		})
	}
}

func TestOpenDBForReadMigratesOnlyAnOlderSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = raw.Close() })
	var latest int
	if err := raw.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&latest); err != nil {
		t.Fatal(err)
	}

	if _, err := raw.Exec(`UPDATE schema_version SET version = ?`, latest+100); err != nil {
		t.Fatal(err)
	}
	if db, err := openDBForRead(path); err == nil {
		_ = db.Close()
		t.Fatal("a newer schema must not open")
	} else if schemaIsOlder(err) {
		t.Errorf("newer schema reported as older: %v", err)
	}

	if _, err := raw.Exec(`UPDATE schema_version SET version = ?`, latest-1); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenSQLiteExisting(path); !schemaIsOlder(err) {
		t.Fatalf("older schema not recognised: %v", err)
	}
}

func dirListing(t *testing.T, dir string) []string {
	t.Helper()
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

// The first read after an upgrade migrates the database rather than failing.
func TestOpenDBForReadMigratesAnOlderSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, path)
	raw, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	var latest int
	if err := raw.QueryRow(`SELECT MAX(version) FROM schema_version`).Scan(&latest); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(`UPDATE schema_version SET version = ?`, latest-1); err != nil {
		t.Fatal(err)
	}
	_ = raw.Close()

	db, err := openDBForRead(path)
	if err != nil {
		t.Fatalf("openDBForRead on an older schema: %v", err)
	}
	studios, err := db.ListStudios()
	_ = db.Close()
	if err != nil || len(studios) != 2 {
		t.Fatalf("ListStudios = %d studios, %v; want 2", len(studios), err)
	}
	ro, err := store.OpenSQLiteExisting(path)
	if err != nil {
		t.Fatalf("the database was not migrated to the current schema: %v", err)
	}
	_ = ro.Close()
}
