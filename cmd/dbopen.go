package cmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/Anastylosis/FSS/internal/store"
)

// openDBForRead opens an existing database for a command that only reads it:
// no lock file, no migration, no created file. A database older than this build
// is the one case that falls back to NewSQLite, so the first read after an
// upgrade migrates exactly as it did before; a newer one is an error.
func openDBForRead(path string) (*store.SQLite, error) {
	db, err := store.OpenSQLiteExisting(path)
	if err == nil {
		return db, nil
	}
	if !schemaIsOlder(err) {
		return nil, err
	}
	return store.NewSQLite(path)
}

// refuseUpgrade is an error when openDBForRead would upgrade the database at
// path. The MCP tools that only read ask it first, because they promise their
// client to change nothing. What else is wrong with the file is left to the
// reader.
func refuseUpgrade(path string) error {
	if path == "" || dbMissing(path) {
		return nil
	}
	db, err := store.OpenSQLiteExisting(path)
	if err == nil {
		_ = db.Close()
		return nil
	}
	if !schemaIsOlder(err) {
		return nil
	}
	return withCode(codeError, fmt.Errorf(
		"the database %s was last used by an older fss, and this tool only reads it, so nothing was done: run `fss list-studios --db=%s` once in a terminal, which upgrades it", path, path))
}

func schemaIsOlder(err error) bool { return errors.Is(err, store.ErrSchemaOlder) }

// openDBCopyForRead opens a database copy nothing else writes, such as the one
// in a forget trash, without changing it. A copy written by an older fss
// cannot be read in place, so a temporary copy of it is migrated instead.
func openDBCopyForRead(path string) (db *store.SQLite, cleanup func(), err error) {
	db, err = store.OpenSQLiteImmutable(path)
	if err == nil {
		return db, func() { _ = db.Close() }, nil
	}
	if !schemaIsOlder(err) {
		return nil, nil, err
	}
	dir, err := os.MkdirTemp("", "fss-dbcopy-")
	if err != nil {
		return nil, nil, err
	}
	tmp := filepath.Join(dir, filepath.Base(path))
	if err := copyFile(path, tmp); err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	db, err = store.NewSQLite(tmp)
	if err != nil {
		_ = os.RemoveAll(dir)
		return nil, nil, err
	}
	return db, func() { _ = db.Close(); _ = os.RemoveAll(dir) }, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
