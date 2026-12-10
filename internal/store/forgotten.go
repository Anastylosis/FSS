package store

import (
	"encoding/json"
	"fmt"
	"time"
)

// forgotten_studios is created on first use, like run_acks, so no migration is
// needed. It records which studios fss forget removed, for fss doctor and
// fss forget --restore.
const forgottenTable = `CREATE TABLE IF NOT EXISTS forgotten_studios (
    studio_url   TEXT PRIMARY KEY,
    forgotten_at TEXT NOT NULL,
    trash        TEXT NOT NULL DEFAULT '',
    files        TEXT NOT NULL DEFAULT '[]'
)`

// forgottenColumns is the table's current shape. A table of another shape is
// from an unreleased build: reads ignore it and the next forget replaces it.
var forgottenColumns = []string{"studio_url", "forgotten_at", "trash", "files"}

// ForgottenTable is the first-use table recording forgotten studios; tests that
// list the database's tables exempt it.
const ForgottenTable = "forgotten_studios"

// ForgottenRecord is what fss forget recorded about a studio it removed.
type ForgottenRecord struct {
	At time.Time
	// Trash is the name of the trash folder the forget wrote.
	Trash string
	// Files are the studio's JSON files left in out_dir, as they were then.
	Files []ForgottenFile
}

// ForgottenFile is one file a forget left behind, by base name and the
// SHA-256 of its content.
type ForgottenFile struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
}

// forgottenShape reports whether the table exists and has the current shape.
func forgottenShape(q execQuerier) (exists, current bool, err error) {
	rows, err := q.Query(`SELECT name FROM pragma_table_info('forgotten_studios')`)
	if err != nil {
		return false, false, err
	}
	defer func() { _ = rows.Close() }()
	var cols []string
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return false, false, err
		}
		cols = append(cols, c)
	}
	if err := rows.Err(); err != nil {
		return false, false, err
	}
	if len(cols) == 0 {
		return false, false, nil
	}
	if len(cols) != len(forgottenColumns) {
		return true, false, nil
	}
	for i, c := range cols {
		if c != forgottenColumns[i] {
			return true, false, nil
		}
	}
	return true, true, nil
}

// recordForgotten writes key's record, replacing an earlier one, and a table
// of an older shape.
func recordForgotten(q execQuerier, key StudioKey, rec ForgottenRecord) error {
	exists, current, err := forgottenShape(q)
	if err != nil {
		return err
	}
	if exists && !current {
		if _, err := q.Exec(`DROP TABLE forgotten_studios`); err != nil {
			return err
		}
	}
	if _, err := q.Exec(forgottenTable); err != nil {
		return err
	}
	files := rec.Files
	if files == nil {
		files = []ForgottenFile{}
	}
	b, err := json.Marshal(files)
	if err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO forgotten_studios (studio_url, forgotten_at, trash, files) VALUES (?, ?, ?, ?)
		ON CONFLICT(studio_url) DO UPDATE SET forgotten_at = excluded.forgotten_at, trash = excluded.trash, files = excluded.files`,
		key.url, timeStr(rec.At), rec.Trash, string(b))
	return err
}

// Forgotten returns the record of each forgotten studio not stored again
// since: writing a studio row clears it.
func (s *SQLite) Forgotten() (map[string]ForgottenRecord, error) {
	return readForgotten(s.db, "")
}

func readForgotten(q execQuerier, url string) (map[string]ForgottenRecord, error) {
	out := map[string]ForgottenRecord{}
	if _, current, err := forgottenShape(q); err != nil || !current {
		return out, err
	}
	query := `SELECT studio_url, forgotten_at, trash, files FROM forgotten_studios`
	var args []any
	if url != "" {
		query += ` WHERE studio_url = ?`
		args = append(args, url)
	}
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var u, at, files string
		var rec ForgottenRecord
		if err := rows.Scan(&u, &at, &rec.Trash, &files); err != nil {
			return nil, err
		}
		if rec.At, err = parseStr(at); err != nil {
			return nil, fmt.Errorf("parsing forgotten time for %s: %w", u, err)
		}
		if err := json.Unmarshal([]byte(files), &rec.Files); err != nil {
			return nil, fmt.Errorf("parsing forgotten files for %s: %w", u, err)
		}
		out[u] = rec
	}
	return out, rows.Err()
}

func clearForgotten(q execQuerier, key StudioKey) error {
	return clearForgottenURL(q, key.url)
}

func clearForgottenURL(q execQuerier, url string) error {
	// A table of another shape is ignored, as reads do: it cannot fail a save.
	if _, current, err := forgottenShape(q); err != nil || !current {
		return err
	}
	_, err := q.Exec(`DELETE FROM forgotten_studios WHERE studio_url = ?`, url)
	return err
}
