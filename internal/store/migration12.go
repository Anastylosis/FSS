package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// migration12 adds the run history. See docs/storage.md.
const migration12 = `
CREATE TABLE IF NOT EXISTS scrape_runs (
    id                 INTEGER PRIMARY KEY AUTOINCREMENT,
    studio_url         TEXT NOT NULL,
    site_id            TEXT NOT NULL DEFAULT '',
    mode               TEXT NOT NULL,
    started_at         TEXT NOT NULL,
    duration_seconds   REAL NOT NULL DEFAULT 0,
    status             TEXT NOT NULL,
    reason             TEXT NOT NULL DEFAULT '',
    exit_code          INTEGER NOT NULL DEFAULT 0,
    complete           INTEGER NOT NULL DEFAULT 0,
    stopped_early      INTEGER NOT NULL DEFAULT 0,
    fresh              INTEGER NOT NULL DEFAULT 0,
    stored             INTEGER NOT NULL DEFAULT 0,
    seen               INTEGER NOT NULL DEFAULT 0,
    coverage           REAL,
    new_scenes         INTEGER NOT NULL DEFAULT 0,
    removed            INTEGER NOT NULL DEFAULT 0,
    soft_deleted       INTEGER NOT NULL DEFAULT 0,
    failures_transport INTEGER NOT NULL DEFAULT 0,
    failures_parse     INTEGER NOT NULL DEFAULT 0,
    failures_absent    INTEGER NOT NULL DEFAULT 0,
    failures_unknown   INTEGER NOT NULL DEFAULT 0,
    guards             TEXT NOT NULL DEFAULT '',
    filled_title       INTEGER NOT NULL DEFAULT 0,
    filled_date        INTEGER NOT NULL DEFAULT 0,
    filled_performers  INTEGER NOT NULL DEFAULT 0,
    filled_tags        INTEGER NOT NULL DEFAULT 0,
    filled_duration    INTEGER NOT NULL DEFAULT 0,
    filled_thumbnail   INTEGER NOT NULL DEFAULT 0,
    filled_description INTEGER NOT NULL DEFAULT 0,
    filled_price       INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_scrape_runs_studio ON scrape_runs(studio_url, id);
`

func (s *SQLite) applyMigration12() error {
	return s.applyMigration(migration12, 12)
}

const runColumns = `studio_url, site_id, mode, started_at, duration_seconds, status, reason, exit_code,
	complete, stopped_early, fresh, stored, seen, coverage, new_scenes, removed, soft_deleted,
	failures_transport, failures_parse, failures_absent, failures_unknown, guards,
	filled_title, filled_date, filled_performers, filled_tags, filled_duration, filled_thumbnail,
	filled_description, filled_price`

// RecordRun inserts one run and drops the studio's runs beyond
// RunsKeptPerStudio, in one transaction.
func (s *SQLite) RecordRun(key StudioKey, r RunRecord) error {
	r.StudioURL = key.url
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertRun(tx, r); err != nil {
		return err
	}
	if err := trimRuns(tx, r.StudioURL); err != nil {
		return err
	}
	return tx.Commit()
}

func insertRun(tx *sql.Tx, r RunRecord) error {
	var cov sql.NullFloat64
	if r.Coverage != nil {
		cov = sql.NullFloat64{Float64: *r.Coverage, Valid: true}
	}
	f := r.Filled
	if _, err := tx.Exec(`INSERT INTO scrape_runs (`+runColumns+`)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.StudioURL, r.SiteID, r.Mode, timeStr(r.StartedAt), r.DurationSeconds, r.Status, r.Reason, r.ExitCode,
		r.Complete, r.StoppedEarly, r.Fresh, r.Stored, r.Seen, cov, r.New, r.Removed, r.SoftDeleted,
		r.Failures.Transport, r.Failures.Parse, r.Failures.Absent, r.Failures.Unknown, strings.Join(r.Guards, ","),
		f.Title, f.Date, f.Performers, f.Tags, f.Duration, f.Thumbnail, f.Description, f.Price,
	); err != nil {
		return fmt.Errorf("recording run: %w", err)
	}
	return nil
}

func trimRuns(tx *sql.Tx, studioURL string) error {
	if _, err := tx.Exec(`DELETE FROM scrape_runs WHERE studio_url = ? AND id NOT IN (
		SELECT id FROM scrape_runs WHERE studio_url = ? ORDER BY id DESC LIMIT ?)`,
		studioURL, studioURL, RunsKeptPerStudio); err != nil {
		return fmt.Errorf("trimming run history: %w", err)
	}
	return nil
}

// Runs returns the run history, oldest first.
func (s *SQLite) Runs() ([]RunRecord, error) {
	return s.queryRuns(``)
}

// StudioRuns returns one studio's run history, oldest first.
func (s *SQLite) StudioRuns(key StudioKey) ([]RunRecord, error) {
	return s.queryRuns(`WHERE studio_url = ?`, key.url)
}

// LastRun is what LastRuns reads for one studio.
type LastRun struct {
	// Started and Status are the latest run whose status is not the skipped
	// one; both are zero when there is none.
	Started time.Time
	Status  string
	// Latest is the status of the latest run of any status.
	Latest string
}

// LastRuns returns each studio's LastRun, keyed by stored studio URL, in one
// query: a whole marketplace's queue is ordered by it without reading every
// run.
func (s *SQLite) LastRuns(skipStatus string) (map[string]LastRun, error) {
	rows, err := s.db.Query(`SELECT l.studio_url, r.started_at, r.status, a.status FROM
		(SELECT studio_url, MAX(id) AS any_id, MAX(CASE WHEN status <> ? THEN id END) AS id FROM scrape_runs GROUP BY studio_url) l
		JOIN scrape_runs a ON a.id = l.any_id
		LEFT JOIN scrape_runs r ON r.id = l.id`, skipStatus)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]LastRun{}
	for rows.Next() {
		var u, latest string
		var started, status sql.NullString
		if err := rows.Scan(&u, &started, &status, &latest); err != nil {
			return nil, err
		}
		lr := LastRun{Status: status.String, Latest: latest}
		if started.Valid {
			if lr.Started, err = parseStr(started.String); err != nil {
				return nil, fmt.Errorf("parsing started_at: %w", err)
			}
		}
		out[u] = lr
	}
	return out, rows.Err()
}

func (s *SQLite) queryRuns(where string, args ...any) ([]RunRecord, error) {
	return queryRuns(s.db, where, args...)
}

func queryRuns(q execQuerier, where string, args ...any) ([]RunRecord, error) {
	rows, err := q.Query(`SELECT `+runColumns+` FROM scrape_runs `+where+` ORDER BY id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunRecord
	for rows.Next() {
		var r RunRecord
		var started, guards string
		var cov sql.NullFloat64
		f := &r.Filled
		if err := rows.Scan(&r.StudioURL, &r.SiteID, &r.Mode, &started, &r.DurationSeconds, &r.Status, &r.Reason, &r.ExitCode,
			&r.Complete, &r.StoppedEarly, &r.Fresh, &r.Stored, &r.Seen, &cov, &r.New, &r.Removed, &r.SoftDeleted,
			&r.Failures.Transport, &r.Failures.Parse, &r.Failures.Absent, &r.Failures.Unknown, &guards,
			&f.Title, &f.Date, &f.Performers, &f.Tags, &f.Duration, &f.Thumbnail, &f.Description, &f.Price); err != nil {
			return nil, err
		}
		if r.StartedAt, err = parseStr(started); err != nil {
			return nil, fmt.Errorf("parsing started_at: %w", err)
		}
		if cov.Valid {
			v := cov.Float64
			r.Coverage = &v
		}
		if guards != "" {
			r.Guards = strings.Split(guards, ",")
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// MergeRuns adds the runs the studio does not already have, matched by
// StartedAt, and leaves its history ordered by StartedAt. It returns how many
// were added.
func (s *SQLite) MergeRuns(key StudioKey, add []RunRecord) (int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()
	added, err := mergeRunsTx(tx, key, add)
	if err != nil || added == 0 {
		return 0, err
	}
	return added, tx.Commit()
}

func mergeRunsTx(tx *sql.Tx, key StudioKey, add []RunRecord) (int, error) {
	have, err := queryRuns(tx, `WHERE studio_url = ?`, key.url)
	if err != nil {
		return 0, err
	}
	merged, added := mergeRunLists(have, add, key.url)
	if added == 0 {
		return 0, nil
	}
	if _, err := tx.Exec(`DELETE FROM scrape_runs WHERE studio_url = ?`, key.url); err != nil {
		return 0, err
	}
	for _, r := range merged {
		if err := insertRun(tx, r); err != nil {
			return 0, err
		}
	}
	return added, nil
}

// expectedTables is what a fully migrated database holds.
var expectedTables = []string{
	"schema_version", "scenes", "price_history", "studios", "performers", "tags", "categories",
	"scene_performers", "scene_tags", "scene_categories", "scene_external_ids", "scrape_runs",
}

// MissingTables names the tables a migrated database should have and does
// not, for fss doctor.
func (s *SQLite) MissingTables() ([]string, error) {
	var missing []string
	for _, name := range expectedTables {
		var n int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			missing = append(missing, name)
		}
	}
	return missing, nil
}
