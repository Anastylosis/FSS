package cmd

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
)

const fixtureStudio = "https://www.example.com/studio-a"

var oldSchemaFixtures = []string{"schema0.db", "schema1.db", "schema2.db", "schema9.db", "schema11.db"}

// copyFixture copies a migration fixture to dir/fss.db; fixtures are never
// opened in place.
func copyFixture(t *testing.T, name, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "internal", "store", "testdata", "migrations", name))
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "fss.db")
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// treeState is every entry under dir with its size, mtime and content.
func treeState(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) && p == dir {
				return nil
			}
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		// A directory's mtime moves when a reader's -wal/-shm come and go.
		v := fi.Mode().String()
		if fi.Mode().IsRegular() {
			v += fmt.Sprintf(" %d %d", fi.Size(), fi.ModTime().UnixNano())
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			v += fmt.Sprintf(" %x", sha256.Sum256(b))
		}
		out[p] = v
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// rawSchemaVersion reads the version of a rollback-journal fixture, which a
// plain read leaves without sidecars.
func rawSchemaVersion(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	var have, v int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_version'`).Scan(&have); err != nil {
		t.Fatal(err)
	}
	if have > 0 {
		if err := db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&v); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

func TestForgetDryRunLeavesAnOldSchemaAlone(t *testing.T) {
	for _, fx := range oldSchemaFixtures {
		t.Run(fx, func(t *testing.T) {
			root := forgetEnv(t)
			dir := t.TempDir()
			path := copyFixture(t, fx, dir)
			version := rawSchemaVersion(t, path)
			before := treeState(t, dir)
			for name, o := range map[string]forgetOpts{
				"studio": dbOpts(path, fixtureStudio),
				"all":    {db: &path, all: true},
			} {
				_, err := forgetCore(context.Background(), nil, o)
				if !errors.Is(err, store.ErrSchemaOlder) || !strings.Contains(err.Error(), "--apply") {
					t.Errorf("%s: err = %v, want the older-schema error naming --apply", name, err)
				}
				if got := treeState(t, dir); !reflect.DeepEqual(got, before) {
					t.Fatalf("%s: dry run changed the directory:\n%v\nwant\n%v", name, got, before)
				}
			}
			if got := rawSchemaVersion(t, path); got != version {
				t.Errorf("schema version %d → %d", version, got)
			}
			if _, err := os.Stat(root); !os.IsNotExist(err) {
				t.Errorf("dry run created the trash root: %v", err)
			}
		})
	}
}

func TestForgetRestoreDryRunLeavesAnOldSchemaAlone(t *testing.T) {
	forgetEnv(t)
	dir := t.TempDir()
	path := copyFixture(t, "schema9.db", dir)
	o := dbOpts(path, fixtureStudio)
	o.apply = true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	// The trash now names this path; put an old-schema database back there.
	for _, p := range []string{path, path + ".migrate.lock", path + "-wal", path + "-shm"} {
		_ = os.Remove(p)
	}
	copyFixture(t, "schema9.db", dir)
	before := treeState(t, dir)
	_, err := forgetCore(context.Background(), nil, forgetOpts{db: &path, restore: true})
	if !errors.Is(err, store.ErrSchemaOlder) {
		t.Errorf("err = %v, want the older-schema error", err)
	}
	if got := treeState(t, dir); !reflect.DeepEqual(got, before) {
		t.Errorf("restore dry run changed the directory:\n%v\nwant\n%v", got, before)
	}
}

// A current-schema database copied alone into a fresh directory: a dry run of
// forget, --all and --restore must leave exactly that one file.
func TestForgetDryRunCreatesNoSidecarOrLock(t *testing.T) {
	root := forgetEnv(t)
	seeded := filepath.Join(t.TempDir(), "fss.db")
	seedForgetDB(t, seeded)
	o := dbOpts(seeded, targetURL)
	o.apply = true
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	seedForgetDB(t, seeded)
	data, err := os.ReadFile(seeded)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "fss.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Point the trash at the copy so the restore dry run reads it.
	trash := filepath.Join(root, "20260102T030405Z")
	man, err := readManifest(trash)
	if err != nil {
		t.Fatal(err)
	}
	man.Store.Path = path
	if err := writeManifest(trash, man); err != nil {
		t.Fatal(err)
	}

	before, trashBefore := treeState(t, dir), treeState(t, root)
	for name, o := range map[string]forgetOpts{
		"studio":  dbOpts(path, targetURL),
		"all":     {db: &path, all: true},
		"restore": {db: &path, restore: true},
	} {
		res, err := forgetCore(context.Background(), nil, o)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "restore" && (res.Restore.Chosen == "" || len(res.Restore.Studios) != 1) {
			t.Errorf("restore dry run = %+v", res.Restore)
		}
		if got := treeState(t, dir); !reflect.DeepEqual(got, before) {
			t.Errorf("%s: dry run changed the directory:\n%v\nwant\n%v", name, got, before)
		}
		if got := treeState(t, root); !reflect.DeepEqual(got, trashBefore) {
			t.Errorf("%s: dry run changed the trash", name)
		}
	}
}

func TestForgetDryRunMissingDatabaseCreatesNothing(t *testing.T) {
	root := forgetEnv(t)
	sub := filepath.Join(t.TempDir(), "not-yet")
	path := filepath.Join(sub, "fss.db")
	c := &config.Config{DB: &path}
	for name, run := range map[string]func() error{
		"configured": func() error {
			_, err := forgetCore(context.Background(), c, forgetOpts{urls: []string{targetURL}})
			return err
		},
		"flag":    func() error { _, err := forgetCore(context.Background(), nil, dbOpts(path, targetURL)); return err },
		"all":     func() error { _, err := forgetCore(context.Background(), c, forgetOpts{all: true}); return err },
		"restore": func() error { _, err := forgetCore(context.Background(), c, forgetOpts{restore: true}); return err },
	} {
		err := run()
		if name != "restore" && err == nil {
			t.Errorf("%s: a missing database is not an error", name)
		}
		if _, err := os.Stat(sub); !os.IsNotExist(err) {
			t.Fatalf("%s: dry run created the database directory", name)
		}
		if _, err := os.Stat(root); !os.IsNotExist(err) {
			t.Fatalf("%s: dry run created the trash root", name)
		}
	}
}

func TestForgetApplyStillMigratesAnOldSchema(t *testing.T) {
	forgetEnv(t)
	path := copyFixture(t, "schema9.db", t.TempDir())
	o := dbOpts(path, fixtureStudio)
	o.apply = true
	res, err := forgetCore(context.Background(), nil, o)
	if err != nil || res.Studios[0].Status != forgetRemoved {
		t.Fatalf("%+v, %v", res, err)
	}
	db, err := store.OpenSQLiteExisting(path)
	if err != nil {
		t.Fatalf("not migrated: %v", err)
	}
	defer func() { _ = db.Close() }()
	if fp, err := db.Footprint(store.KeyFor(fixtureStudio)); err != nil || fp.Present() {
		t.Errorf("studio still present: %+v, %v", fp, err)
	}
}

// The preview before the DELETE prompt belongs to an applying run, so an old
// schema does not stop --all --apply at a terminal.
func TestForgetAllApplyPromptOnAnOldSchema(t *testing.T) {
	forgetEnv(t)
	oldTerm, oldIn := stdinIsTerminal, promptIn
	t.Cleanup(func() { stdinIsTerminal, promptIn = oldTerm, oldIn })
	stdinIsTerminal = func() bool { return true }
	promptIn = strings.NewReader("DELETE\n")
	path := copyFixture(t, "schema9.db", t.TempDir())
	if _, err := runGolden(t, "forget", "--db="+path, "--all", "--apply"); err != nil {
		t.Fatal(err)
	}
	db, err := store.OpenSQLiteExisting(path)
	if err != nil {
		t.Fatalf("not migrated: %v", err)
	}
	defer func() { _ = db.Close() }()
	if keys, err := db.StoredKeys(); err != nil || len(keys) != 0 {
		t.Errorf("left %v, %v", keys, err)
	}
}

func TestForgetFlatDryRunWritesNothing(t *testing.T) {
	root := forgetEnv(t)
	dir := t.TempDir()
	flat := store.NewFlat(dir, nil)
	for _, u := range []string{targetURL, keeperURL} {
		key := store.KeyFor(u)
		if err := flat.Save(key, keeperScenes()); err != nil {
			t.Fatal(err)
		}
		if err := flat.RecordRun(key, store.RunRecord{Mode: "full", StartedAt: forgetClock, Status: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	empty := ""
	o := forgetOpts{urls: []string{targetURL}, db: &empty, outDir: dir, apply: true}
	if _, err := forgetCore(context.Background(), nil, o); err != nil {
		t.Fatal(err)
	}
	if err := flat.Save(store.KeyFor(targetURL), keeperScenes()); err != nil {
		t.Fatal(err)
	}
	before, trashBefore := treeState(t, dir), treeState(t, root)
	for name, o := range map[string]forgetOpts{
		"studio":  {urls: []string{targetURL}, db: &empty, outDir: dir, files: true},
		"all":     {all: true, db: &empty, outDir: dir},
		"restore": {restore: true, db: &empty, outDir: dir},
	} {
		if _, err := forgetCore(context.Background(), nil, o); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := treeState(t, dir); !reflect.DeepEqual(got, before) {
			t.Errorf("%s: dry run changed out_dir", name)
		}
		if got := treeState(t, root); !reflect.DeepEqual(got, trashBefore) {
			t.Errorf("%s: dry run changed the trash", name)
		}
	}
}
