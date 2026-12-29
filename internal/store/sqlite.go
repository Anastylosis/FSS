package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/models"

	// Also registers the cgo-free "sqlite" driver with database/sql.
	sqlite "modernc.org/sqlite"
)

// SQLite is the optional store backed by a SQLite database.
// Enabled with the --db flag. JSON/CSV are exported from it on request.
type SQLite struct {
	db      *sql.DB
	lockDir string
}

func NewSQLite(path string) (*SQLite, error) {
	// The sidecar lock covers opening as well as migrating. migrate reads the
	// schema version outside any transaction, so two openers of a fresh database
	// would both start from version 0 and the loser would replay migrations over
	// the winner's finished schema; the first connection's journal_mode change
	// is likewise not retried by busy_timeout.
	if path != "" && !strings.HasPrefix(path, ":memory:") {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, fmt.Errorf("creating lock dir: %w", err)
		}
		lock, err := lockFileCtx(context.Background(), path+".migrate.lock", "database open")
		if err != nil {
			return nil, err
		}
		defer func() { _ = lock.Close() }()
		// SQLite gives -wal and -shm the main file's mode, so creating it
		// private here keeps the sidecars private; an existing file is left as is.
		if err := createPrivate(path); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, fmt.Errorf("opening sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1) // SQLite does not support concurrent writes
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("opening sqlite %s: %w", path, err)
	}
	s := &SQLite{db: db, lockDir: filepath.Dir(path)}
	if err := s.migrate(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("migrating schema: %w", err)
	}
	return s, nil
}

// createPrivate creates an empty file with mode 0600 unless one exists; an
// empty file is a valid new database.
func createPrivate(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("creating database %s: %w", path, err)
	}
	return f.Close()
}

// OpenSQLiteExisting opens a database that must already exist and be at this
// build's schema version. It never creates the file or its directory, takes no
// lock file and runs no migration, so a read-only command never changes what a
// database holds (closing last may checkpoint its WAL into the file). The
// connection refuses writes (query_only) but is opened read-write: a mode=ro
// connection creates -wal and -shm and cannot remove them, while
// this one takes part in WAL locking like any writer and, if last to close,
// removes them.
func OpenSQLiteExisting(path string) (*SQLite, error) {
	s, err := openExisting(path, "mode=rw&_pragma=query_only(1)")
	if err == nil || !isReadOnlyDirectory(err) {
		return s, err
	}
	// We cannot create a -wal here; with none present nothing is writing,
	// short of a user with more rights starting a scrape mid-read.
	if _, statErr := os.Stat(path + "-wal"); statErr == nil {
		return openExisting(path, "mode=ro")
	}
	return openExisting(path, "immutable=1")
}

// OpenSQLiteImmutable is OpenSQLiteExisting for a file nothing else writes,
// such as the database copy in a forget trash: SQLite then touches no -wal or
// -shm file, so opening leaves the directory as it was. Do not use it on a
// database another process may be writing.
func OpenSQLiteImmutable(path string) (*SQLite, error) {
	return openExisting(path, "immutable=1")
}

func openExisting(path, mode string) (*SQLite, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	db, err := sql.Open("sqlite", existingDSN(path, mode))
	if err != nil {
		return nil, fmt.Errorf("opening sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(1)
	s := &SQLite{db: db, lockDir: filepath.Dir(path)}
	if err := s.checkSchemaVersion(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// existingDSN leaves out journal_mode and _txlock: a reader neither changes
// the journal mode nor takes the write lock.
func existingDSN(path, mode string) string {
	dsn := sqliteDSN(path)
	i := strings.Index(dsn, "?")
	return dsn[:i] + "?" + mode + "&_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")&_pragma=foreign_keys(1)"
}

// isReadOnlyDirectory reports SQLITE_READONLY_DIRECTORY: the -wal or -shm
// file could not be created.
func isReadOnlyDirectory(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code() == 1544
}

// ErrSchemaOlder and ErrSchemaNewer are what the read-only openers return for
// a database this build would have to migrate, or cannot read.
var (
	ErrSchemaOlder = errors.New("database schema is older than this fss")
	ErrSchemaNewer = errors.New("database schema is newer than this fss")
)

func (s *SQLite) checkSchemaVersion() error {
	version, err := s.schemaVersion()
	if err != nil {
		return err
	}
	if version > latestSchemaVersion {
		return fmt.Errorf("%w: version %d but this fss only understands up to %d; upgrade fss", ErrSchemaNewer, version, latestSchemaVersion)
	}
	if version < latestSchemaVersion {
		return fmt.Errorf("%w: version %d but this fss expects %d; run a scrape or `fss import` against it once to upgrade it", ErrSchemaOlder, version, latestSchemaVersion)
	}
	return nil
}

func (s *SQLite) schemaVersion() (int, error) {
	var version, haveTable int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='schema_version'`).Scan(&haveTable); err != nil {
		return 0, fmt.Errorf("reading schema version: %w", err)
	}
	if haveTable > 0 {
		if err := s.db.QueryRow(`SELECT COALESCE(MAX(version), 0) FROM schema_version`).Scan(&version); err != nil {
			return 0, fmt.Errorf("reading schema version: %w", err)
		}
	}
	return version, nil
}

// busyTimeoutMS is a variable so tests can make a held lock fail quickly.
var busyTimeoutMS = 60000

// sqliteDSN carries the pragmas in the DSN so every pooled connection gets
// them, not only the first. _txlock=immediate takes the write lock at BEGIN:
// a deferred transaction that opens with a read and upgrades after another
// writer commits gets SQLITE_BUSY_SNAPSHOT, which busy_timeout never retries.
func sqliteDSN(path string) string {
	prefix := "file:"
	if strings.HasPrefix(path, "/") {
		// file:// would read a leading // as a URI authority.
		path = filepath.Clean(path)
		prefix = "file://"
	}
	esc := strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
	return prefix + esc + "?_pragma=busy_timeout(" + strconv.Itoa(busyTimeoutMS) + ")&_pragma=foreign_keys(1)" +
		"&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate"
}

// enableForeignKeys restores the pragma after a migration that had to turn it
// off. A failure here would leave every ON DELETE CASCADE dead, so it is an error.
func (s *SQLite) enableForeignKeys() error {
	if _, err := s.db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		return fmt.Errorf("re-enabling foreign keys: %w", err)
	}
	return nil
}

func (s *SQLite) Close() error { return s.db.Close() }

func (s *SQLite) Lock(key StudioKey) (io.Closer, error) {
	return s.LockContext(context.Background(), key)
}

// LockContext is Lock with a cancellable wait.
func (s *SQLite) LockContext(ctx context.Context, key StudioKey) (io.Closer, error) {
	studioURL := key.url
	return lockStudioFile(ctx, s.lockDir, studioURL)
}

// ---- schema ----

// baseSchema creates the core tables present since v0. The performers/tags/categories
// TEXT columns are kept for backwards compatibility but are no longer read or written.
const baseSchema = `
CREATE TABLE IF NOT EXISTS schema_version (
    version INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS scenes (
    id                TEXT NOT NULL,
    site_id           TEXT NOT NULL,
    studio_url        TEXT NOT NULL,
    title             TEXT NOT NULL DEFAULT '',
    url               TEXT NOT NULL DEFAULT '',
    date              TEXT,
    description       TEXT DEFAULT '',
    thumbnail         TEXT DEFAULT '',
    preview           TEXT DEFAULT '',
    performers        TEXT DEFAULT '[]',
    director          TEXT DEFAULT '',
    studio            TEXT DEFAULT '',
    tags              TEXT DEFAULT '[]',
    categories        TEXT DEFAULT '[]',
    series            TEXT DEFAULT '',
    series_part       INTEGER DEFAULT 0,
    duration          INTEGER DEFAULT 0,
    resolution        TEXT DEFAULT '',
    width             INTEGER DEFAULT 0,
    height            INTEGER DEFAULT 0,
    format            TEXT DEFAULT '',
    views             INTEGER DEFAULT 0,
    likes             INTEGER DEFAULT 0,
    comments          INTEGER DEFAULT 0,
    lowest_price      REAL DEFAULT 0,
    lowest_price_date TEXT,
    scraped_at        TEXT NOT NULL,
    deleted_at        TEXT,
    PRIMARY KEY (id, site_id)
);

CREATE TABLE IF NOT EXISTS price_history (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    scene_id         TEXT NOT NULL,
    site_id          TEXT NOT NULL,
    date             TEXT NOT NULL,
    regular          REAL NOT NULL DEFAULT 0,
    discounted       REAL DEFAULT 0,
    is_free          INTEGER NOT NULL DEFAULT 0,
    is_on_sale       INTEGER NOT NULL DEFAULT 0,
    discount_percent INTEGER DEFAULT 0
);

CREATE TABLE IF NOT EXISTS studios (
    url              TEXT PRIMARY KEY,
    site_id          TEXT NOT NULL,
    name             TEXT DEFAULT '',
    added_at         TEXT NOT NULL,
    last_scraped_at  TEXT
);

CREATE INDEX IF NOT EXISTS idx_scenes_studio_url ON scenes(studio_url);
CREATE INDEX IF NOT EXISTS idx_price_history_scene ON price_history(scene_id, site_id);
`

func (s *SQLite) migrate() error {
	version, err := s.schemaVersion()
	if err != nil {
		return err
	}
	if version > latestSchemaVersion {
		return fmt.Errorf("database schema is version %d but this fss only understands up to %d; upgrade fss", version, latestSchemaVersion)
	}

	if _, err := s.db.Exec(baseSchema); err != nil {
		return err
	}

	if version < 1 {
		if err := s.applyMigration1(); err != nil {
			return fmt.Errorf("migration 1: %w", err)
		}
	}
	if version < 2 {
		if err := s.applyMigration2(); err != nil {
			return fmt.Errorf("migration 2: %w", err)
		}
	}
	if version < 3 {
		if err := s.applyMigration3(); err != nil {
			return fmt.Errorf("migration 3: %w", err)
		}
	}
	if version < 4 {
		if err := s.applyMigration4(); err != nil {
			return fmt.Errorf("migration 4: %w", err)
		}
	}
	if version < 5 {
		if err := s.applyMigration5(); err != nil {
			return fmt.Errorf("migration 5: %w", err)
		}
	}
	if version < 6 {
		if err := s.applyMigration6(); err != nil {
			return fmt.Errorf("migration 6: %w", err)
		}
	}
	if version < 7 {
		if err := s.applyMigration7(); err != nil {
			return fmt.Errorf("migration 7: %w", err)
		}
	}
	if version < 8 {
		if err := s.applyMigration8(); err != nil {
			return fmt.Errorf("migration 8: %w", err)
		}
	}
	if version < 9 {
		if err := s.applyMigration9(); err != nil {
			return fmt.Errorf("migration 9: %w", err)
		}
	}
	if version < 10 {
		if err := s.applyMigration10(); err != nil {
			return fmt.Errorf("migration 10: %w", err)
		}
	}
	if version < 11 {
		if err := s.applyMigration11(); err != nil {
			return fmt.Errorf("migration 11: %w", err)
		}
	}
	if version < 12 {
		if err := s.applyMigration12(); err != nil {
			return fmt.Errorf("migration 12: %w", err)
		}
	}
	if version < 13 {
		if err := s.applyMigration13(); err != nil {
			return fmt.Errorf("migration 13: %w", err)
		}
	}
	return nil
}

// ---- Store interface ----

// rowQuerier is what the relation loaders need; *sql.Conn satisfies it, which
// lets Load run every query on the one connection holding its read transaction.
type rowQuerier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func (s *SQLite) Load(key StudioKey) ([]models.Scene, error) {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	// A deferred BEGIN (the DSN's _txlock applies to Begin, not to this) gives
	// all five queries one WAL snapshot without taking the write lock.
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return nil, err
	}
	defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()
	return s.loadFrom(ctx, conn, key.url)
}

func (s *SQLite) loadFrom(ctx context.Context, conn rowQuerier, studioURL string) ([]models.Scene, error) {
	// Every column below carrying a DEFAULT is still nullable — a DEFAULT only
	// applies when the column is omitted on insert, not when NULL is written
	// explicitly. A single NULL would otherwise fail the row scan and take the
	// whole studio's Load down with it, so they are coalesced here rather than
	// scanned into a sql.Null* per field. `date` is the one column with no
	// default at all, and is the likeliest to be NULL in a hand-edited or
	// externally-written database.
	rows, err := conn.QueryContext(ctx, `
		SELECT id, site_id, studio_url,
		       COALESCE(title, ''), COALESCE(url, ''),
		       COALESCE(date, ''), COALESCE(description, ''),
		       COALESCE(thumbnail, ''), COALESCE(preview, ''),
		       COALESCE(director, ''), COALESCE(studio, ''),
		       COALESCE(series, ''), COALESCE(series_part, 0),
		       COALESCE(duration, 0), COALESCE(resolution, ''),
		       COALESCE(width, 0), COALESCE(height, 0), COALESCE(format, ''),
		       COALESCE(views, 0), COALESCE(likes, 0), COALESCE(comments, 0),
		       COALESCE(lowest_price, 0), lowest_price_date,
		       COALESCE(first_seen_at, ''), scraped_at, deleted_at,
		       COALESCE(detail_missing, 0)
		FROM scenes WHERE studio_url = ?`, studioURL)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var scenes []models.Scene
	for rows.Next() {
		sc, err := scanScene(rows)
		if err != nil {
			return nil, err
		}
		scenes = append(scenes, sc)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Ordering happens here rather than in SQL. `ORDER BY scraped_at DESC, id`
	// made SQLite build a temp B-tree over every row in the studio; sorting the
	// already-materialised slice is far cheaper and gives the identical result.
	sort.SliceStable(scenes, func(i, j int) bool {
		if !scenes[i].ScrapedAt.Equal(scenes[j].ScrapedAt) {
			return scenes[i].ScrapedAt.After(scenes[j].ScrapedAt)
		}
		return scenes[i].ID < scenes[j].ID
	})

	if err := s.loadRelation(conn, studioURL, "scene_performers", "performers", "performer_id", scenes); err != nil {
		return nil, err
	}
	if err := s.loadRelation(conn, studioURL, "scene_tags", "tags", "tag_id", scenes); err != nil {
		return nil, err
	}
	if err := s.loadRelation(conn, studioURL, "scene_categories", "categories", "category_id", scenes); err != nil {
		return nil, err
	}
	if err := s.loadPriceHistory(conn, studioURL, scenes); err != nil {
		return nil, err
	}
	if err := s.loadExternalIDs(conn, studioURL, scenes); err != nil {
		return nil, err
	}
	return scenes, nil
}

// Save replaces the stored scene set for key with the passed
// slice. Scenes whose `(id, site_id)` is absent from `scenes` are hard-
// deleted from the `scenes` table (the `scene_performers`,
// `scene_tags`, `scene_categories` join rows cascade away via the
// schema's `ON DELETE CASCADE`; `price_history` rows have no FK
// CASCADE so they are deleted explicitly inside the same transaction).
//
// This matches the Flat store's behaviour, which rewrites the whole
// `<studio>.json` file. The cmd layer's `--full` path relies on this
// contract: it builds `result` from freshly-scraped scenes only and
// expects everything not present to disappear. Incremental and
// `--refresh` modes pass the merged set so nothing is dropped.
func (s *SQLite) Save(key StudioKey, scenes []models.Scene) error {
	if err := validateScenes(scenes); err != nil {
		return err
	}
	var err error
	for attempt := 0; ; attempt++ {
		if err = s.saveOnce(key.url, scenes); err == nil || !isBusy(err) || attempt >= len(saveBackoff) {
			return err
		}
		time.Sleep(saveBackoff[attempt])
	}
}

// saveBackoff is the wait before each retry of a Save that found the database
// busy, on top of the busy_timeout the connection already waited.
var saveBackoff = []time.Duration{200 * time.Millisecond, 500 * time.Millisecond, time.Second, 2 * time.Second}

func (s *SQLite) saveOnce(studioURL string, scenes []models.Scene) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := saveTx(tx, studioURL, scenes); err != nil {
		return err
	}
	return tx.Commit()
}

// isBusy reports SQLITE_BUSY or SQLITE_LOCKED, including their extended codes.
func isBusy(err error) bool {
	var se *sqlite.Error
	if errors.As(err, &se) {
		c := se.Code() & 0xff
		return c == 5 || c == 6
	}
	return false
}

// saveTx is Save's work on a transaction the caller commits.
func saveTx(tx *sql.Tx, studioURL string, scenes []models.Scene) error {
	scenes = withCanonicalStudioURL(scenes, studioURL)
	keep := make(map[sceneKey]struct{}, len(scenes))
	for _, sc := range scenes {
		keep[sceneKey{id: sc.ID, siteID: sc.SiteID}] = struct{}{}
	}

	// One pass over the studio's rows serves two purposes: finding what to
	// delete, and capturing each row's content hash so unchanged scenes can be
	// skipped below. Deliberately no joins — this must stay cheap.
	rows, err := tx.Query(
		`SELECT id, site_id, COALESCE(content_hash, ''), scraped_at, COALESCE(detail_missing, 0) FROM scenes WHERE studio_url = ?`,
		studioURL)
	if err != nil {
		return fmt.Errorf("selecting existing scene keys: %w", err)
	}
	var toDelete []sceneKey
	stored := make(map[sceneKey]storedScene, len(scenes))
	for rows.Next() {
		var k sceneKey
		var st storedScene
		if err := rows.Scan(&k.id, &k.siteID, &st.hash, &st.scrapedAt, &st.detailMissing); err != nil {
			_ = rows.Close()
			return fmt.Errorf("scanning scene key: %w", err)
		}
		if _, kept := keep[k]; !kept {
			toDelete = append(toDelete, k)
			continue
		}
		stored[k] = st
	}
	// A truncated iteration (driver error mid-scan) would yield an incomplete
	// delete-candidate list; abort rather than commit a partial authoritative
	// Save. The deferred Rollback unwinds the transaction.
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterating existing scene keys: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("closing scene-keys cursor: %w", err)
	}

	for _, k := range toDelete {
		// Delete price_history first — no FK CASCADE on that table.
		if _, err := tx.Exec(
			`DELETE FROM price_history WHERE scene_id = ? AND site_id = ? AND studio_url = ?`,
			k.id, k.siteID, studioURL,
		); err != nil {
			return fmt.Errorf("deleting price_history for %s/%s: %w", k.siteID, k.id, err)
		}
		if _, err := tx.Exec(
			`DELETE FROM scenes WHERE id = ? AND site_id = ? AND studio_url = ?`,
			k.id, k.siteID, studioURL,
		); err != nil {
			return fmt.Errorf("deleting scene %s/%s: %w", k.siteID, k.id, err)
		}
	}

	// Only scenes whose stored fingerprint differs need the full write path
	// (row upsert plus three relation syncs plus price history). For the rest,
	// at most `scraped_at` moved, which is one narrow UPDATE.
	//
	// This is what makes an incremental scrape cheap: without it, recording a
	// single new scene in a 59k-scene studio issued ~296,000 statements.
	// One session per Save: it caches prepared statements and entity-name
	// lookups, which is what keeps a first ingest of tens of thousands of
	// scenes from re-parsing its SQL and re-resolving the same names.
	sess := newSaveSession(tx)
	defer sess.close()

	const touchSQL = `UPDATE scenes SET scraped_at = ? WHERE id = ? AND site_id = ? AND studio_url = ?`

	for _, sc := range scenes {
		hash := sceneContentHash(sc)
		if prev, ok := stored[sceneKey{id: sc.ID, siteID: sc.SiteID}]; ok && prev.hash == hash && prev.detailMissing == sc.DetailMissing {
			if now := timeStr(sc.ScrapedAt); now != prev.scrapedAt {
				if _, err := sess.exec(touchSQL, now, sc.ID, sc.SiteID, sc.StudioURL); err != nil {
					return fmt.Errorf("updating scraped_at for %s: %w", sc.ID, err)
				}
			}
			continue
		}
		if err := upsertScene(sess, sc, hash); err != nil {
			return err
		}
	}

	// Prepared statements are bound to the transaction, so release them before
	// committing rather than on the deferred path.
	sess.close()
	if len(scenes) > 0 {
		return clearForgottenURL(tx, studioURL)
	}
	return nil
}

// sceneKey is the composite primary key on the `scenes` table.
type sceneKey struct {
	id     string
	siteID string
}

// storedScene is the cheap per-row state Save reads up front to decide whether
// a scene needs rewriting.
type storedScene struct {
	hash      string
	scrapedAt string
	// Read beside the hash because fss before 1.35.0 opens a newer database
	// and rewrites a row with the unmarked hash, leaving detail_missing set.
	detailMissing bool
}

func (s *SQLite) MarkDeleted(key StudioKey, siteID string, ids []string) error {
	studioURL := key.url
	now := timeStr(time.Now().UTC())
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// content_hash is cleared alongside deleted_at. Save skips any scene whose
	// hash still matches, so a row mutated outside upsertScene must invalidate
	// its fingerprint — otherwise re-saving the scene with DeletedAt == nil
	// would be skipped and the soft-delete would never lift.
	//
	// Any future writer that touches scene state outside upsertScene owes the
	// same invalidation.
	for _, id := range ids {
		if _, err := tx.Exec(
			`UPDATE scenes SET deleted_at = ?, content_hash = ''
			 WHERE id = ? AND site_id = ? AND studio_url = ? AND deleted_at IS NULL`,
			now, id, siteID, studioURL,
		); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) UpsertStudio(key StudioKey, studio models.Studio) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := upsertStudio(tx, key, studio); err != nil {
		return err
	}
	return tx.Commit()
}

// execQuerier is a *sql.DB or a *sql.Tx.
type execQuerier interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func upsertStudio(q execQuerier, key StudioKey, studio models.Studio) error {
	if key == TorrentKey {
		return ErrTorrentKey
	}
	// The key wins over studio.URL, or a studio row could land under a
	// spelling its scenes are not stored under and be orphaned.
	studio.URL = key.url
	_, err := q.Exec(`
		INSERT INTO studios (url, site_id, name, added_at, last_scraped_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(url) DO UPDATE SET
		    name            = CASE WHEN excluded.name != '' THEN excluded.name ELSE studios.name END,
		    last_scraped_at = CASE
		        WHEN excluded.last_scraped_at IS NULL THEN studios.last_scraped_at
		        WHEN studios.last_scraped_at IS NULL OR excluded.last_scraped_at > studios.last_scraped_at THEN excluded.last_scraped_at
		        ELSE studios.last_scraped_at END`,
		studio.URL, studio.SiteID, studio.Name,
		timeStr(studio.AddedAt), timePtrStr(studio.LastScrapedAt),
	)
	if err != nil {
		return err
	}
	return clearForgotten(q, key)
}

func (s *SQLite) ListStudios() ([]models.Studio, error) {
	return s.queryStudios(`
		SELECT url, site_id, name, added_at, last_scraped_at
		FROM studios WHERE url <> ? ORDER BY added_at ASC`, TorrentKey.url)
}

func (s *SQLite) queryStudios(query string, args ...any) ([]models.Studio, error) {
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var studios []models.Studio
	for rows.Next() {
		var st models.Studio
		var addedAt string
		var lastScrapedAt sql.NullString
		if err := rows.Scan(&st.URL, &st.SiteID, &st.Name, &addedAt, &lastScrapedAt); err != nil {
			return nil, err
		}
		if st.AddedAt, err = parseStr(addedAt); err != nil {
			return nil, fmt.Errorf("parsing added_at for %s: %w", st.URL, err)
		}
		if st.LastScrapedAt, err = parseStrPtr(lastScrapedAt); err != nil {
			return nil, fmt.Errorf("parsing last_scraped_at for %s: %w", st.URL, err)
		}
		studios = append(studios, st)
	}
	return studios, rows.Err()
}

// likeEscaper makes a user term literal inside LIKE ... ESCAPE '\'.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// studioOrder returns an ORDER BY body. Studios missing the sort value go last
// in either direction and url breaks every tie, so pages never overlap.
func studioOrder(sortKey string, asc bool) (string, error) {
	dir := "DESC"
	if asc {
		dir = "ASC"
	}
	switch sortKey {
	case "", "added":
		return "added_at " + dir + ", url ASC", nil
	case "name":
		return "(name IS NULL OR name = '') ASC, name COLLATE NOCASE " + dir + ", url ASC", nil
	case "scraped":
		return "(last_scraped_at IS NULL OR last_scraped_at = '') ASC, last_scraped_at " + dir + ", url ASC", nil
	}
	return "", fmt.Errorf("unknown studio sort %q", sortKey)
}

func (s *SQLite) ListStudiosPage(q StudioQuery) ([]models.Studio, int, error) {
	order, err := studioOrder(q.Sort, q.Asc)
	if err != nil {
		return nil, 0, err
	}
	where := ` WHERE url <> ?`
	args := []any{TorrentKey.url}
	if q.Filter != "" {
		pat := "%" + likeEscaper.Replace(q.Filter) + "%"
		where += ` AND (name LIKE ? ESCAPE '\' OR url LIKE ? ESCAPE '\')`
		args = append(args, pat, pat)
	}
	var total int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM studios`+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query := `SELECT url, site_id, name, added_at, last_scraped_at FROM studios` + where + ` ORDER BY ` + order
	if q.Limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, q.Limit, q.Offset)
	} else if q.Offset > 0 {
		query += ` LIMIT -1 OFFSET ?`
		args = append(args, q.Offset)
	}
	studios, err := s.queryStudios(query, args...)
	return studios, total, err
}

func (s *SQLite) Export(format, path string, key StudioKey) error {
	studioURL := key.url
	scenes, err := s.Load(key)
	if err != nil {
		return err
	}
	switch format {
	case "json":
		if scenes == nil {
			scenes = []models.Scene{}
		}
		var scrapedAt time.Time
		var last sql.NullString
		err := s.db.QueryRow(`SELECT last_scraped_at FROM studios WHERE url = ?`, studioURL).Scan(&last)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if t, err := parseStrPtr(last); err != nil {
			return fmt.Errorf("parsing last_scraped_at for %s: %w", studioURL, err)
		} else if t != nil {
			scrapedAt = *t
		}
		sf := models.StudioFile{
			SchemaVersion: models.StoreSchemaVersion,
			StudioURL:     studioURL,
			ScrapedAt:     scrapedAt,
			SceneCount:    len(scenes),
			Scenes:        scenes,
		}
		return WriteJSON(sf, path)
	case "csv":
		return WriteCSV(scenes, path)
	default:
		return fmt.Errorf("unknown export format %q", format)
	}
}

// ---- upsert helpers ----

func upsertScene(sess *saveSession, sc models.Scene, contentHash string) error {
	_, err := sess.exec(`
		INSERT INTO scenes (
		    id, site_id, studio_url, title, url, date, description,
		    thumbnail, preview, performers, director, studio,
		    tags, categories, series, series_part,
		    duration, resolution, width, height, format,
		    views, likes, comments,
		    lowest_price, lowest_price_date, first_seen_at, scraped_at, deleted_at,
		    content_hash, detail_missing
		) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id, site_id, studio_url) DO UPDATE SET
		    title             = excluded.title,
		    url               = excluded.url,
		    date              = excluded.date,
		    description       = excluded.description,
		    thumbnail         = excluded.thumbnail,
		    preview           = excluded.preview,
		    performers        = excluded.performers,
		    director          = excluded.director,
		    studio            = excluded.studio,
		    tags              = excluded.tags,
		    categories        = excluded.categories,
		    series            = excluded.series,
		    series_part       = excluded.series_part,
		    duration          = excluded.duration,
		    resolution        = excluded.resolution,
		    width             = excluded.width,
		    height            = excluded.height,
		    format            = excluded.format,
		    views             = excluded.views,
		    likes             = excluded.likes,
		    comments          = excluded.comments,
		    lowest_price      = excluded.lowest_price,
		    lowest_price_date = excluded.lowest_price_date,
		    -- sticky: a first sighting already on record is never overwritten
		    first_seen_at     = COALESCE(NULLIF(scenes.first_seen_at, ''), excluded.first_seen_at),
		    scraped_at        = excluded.scraped_at,
		    deleted_at        = excluded.deleted_at,
		    content_hash      = excluded.content_hash,
		    detail_missing    = excluded.detail_missing`,
		sc.ID, sc.SiteID, sc.StudioURL, sc.Title, sc.URL,
		timeStr(sc.Date), sc.Description, sc.Thumbnail, sc.Preview,
		"[]", sc.Director, sc.Studio,
		"[]", "[]",
		sc.Series, sc.SeriesPart,
		sc.Duration, sc.Resolution, sc.Width, sc.Height, sc.Format,
		sc.Views, sc.Likes, sc.Comments,
		sc.LowestPrice, timePtrStr(sc.LowestPriceDate),
		timeStr(firstSeenFor(sc, nil)), timeStr(sc.ScrapedAt), timePtrStr(sc.DeletedAt),
		contentHash, boolInt(sc.DetailMissing),
	)
	if err != nil {
		return fmt.Errorf("upserting scene %s: %w", sc.ID, err)
	}

	if err := syncRelation(sess, "performers", "scene_performers", "performer_id", sc.ID, sc.SiteID, sc.StudioURL, sc.Performers, true); err != nil {
		return fmt.Errorf("upserting performers for %s: %w", sc.ID, err)
	}
	if err := syncRelation(sess, "tags", "scene_tags", "tag_id", sc.ID, sc.SiteID, sc.StudioURL, sc.Tags, true); err != nil {
		return fmt.Errorf("upserting tags for %s: %w", sc.ID, err)
	}
	if err := syncRelation(sess, "categories", "scene_categories", "category_id", sc.ID, sc.SiteID, sc.StudioURL, sc.Categories, true); err != nil {
		return fmt.Errorf("upserting categories for %s: %w", sc.ID, err)
	}

	if err := syncExternalIDs(sess, sc); err != nil {
		return fmt.Errorf("upserting external IDs for %s: %w", sc.ID, err)
	}

	return syncPriceHistory(sess, sc)
}

// syncExternalIDs reconciles a scene's external-ID rows: drop sources no longer
// claimed, upsert the rest. Blank sources and blank IDs are skipped.
func syncExternalIDs(sess *saveSession, sc models.Scene) error {
	sources := make([]string, 0, len(sc.ExternalIDs))
	for source, id := range sc.ExternalIDs {
		if source == "" || id == "" {
			continue
		}
		sources = append(sources, source)
	}
	sort.Strings(sources) // deterministic statement text and insert order

	del := `DELETE FROM scene_external_ids WHERE scene_id = ? AND site_id = ? AND studio_url = ?`
	args := []any{sc.ID, sc.SiteID, sc.StudioURL}
	if len(sources) > 0 {
		del += ` AND source NOT IN (?` + strings.Repeat(",?", len(sources)-1) + `)`
		for _, source := range sources {
			args = append(args, source)
		}
	}
	if _, err := sess.exec(del, args...); err != nil {
		return err
	}

	for _, source := range sources {
		if _, err := sess.exec(`
			INSERT INTO scene_external_ids (scene_id, site_id, studio_url, source, external_id)
			VALUES (?,?,?,?,?)
			ON CONFLICT(scene_id, site_id, studio_url, source)
			DO UPDATE SET external_id = excluded.external_id`,
			sc.ID, sc.SiteID, sc.StudioURL, source, sc.ExternalIDs[source],
		); err != nil {
			return err
		}
	}
	return nil
}

var allowedRelationIDs = map[string]bool{
	"performers":       true,
	"tags":             true,
	"categories":       true,
	"scene_performers": true,
	"scene_tags":       true,
	"scene_categories": true,
	"performer_id":     true,
	"tag_id":           true,
	"category_id":      true,
	"position":         true,
}

func validateRelationIDs(names ...string) error {
	for _, n := range names {
		if !allowedRelationIDs[n] {
			return fmt.Errorf("disallowed SQL identifier: %q", n)
		}
	}
	return nil
}

// syncRelation reconciles a scene's junction rows (performers/tags/categories)
// against the desired name list. Rows are keyed by (scene_id, site_id,
// studio_url) so two studio URLs on the same site keep separate relations.
func syncRelation(sess *saveSession, entityTable, junctionTable, fkCol, sceneID, siteID, studioURL string, names []string, withPosition bool) error {
	if err := validateRelationIDs(entityTable, junctionTable, fkCol); err != nil {
		return err
	}
	type want struct {
		name     string
		position int
	}
	seen := make(map[string]struct{}, len(names))
	desired := make([]want, 0, len(names))
	for i, name := range names {
		if name == "" {
			continue
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		desired = append(desired, want{name: name, position: i})
	}
	desiredSet := make(map[string]int, len(desired))
	for _, w := range desired {
		desiredSet[w.name] = w.position
	}

	type linked struct {
		id       int64
		position int
	}
	posCol := "0"
	if withPosition {
		posCol = "j.position"
	}
	rows, err := sess.query(
		`SELECT e.name, j.`+fkCol+`, `+posCol+`
		 FROM `+junctionTable+` j
		 JOIN `+entityTable+` e ON j.`+fkCol+` = e.id
		 WHERE j.scene_id = ? AND j.site_id = ? AND j.studio_url = ?`,
		sceneID, siteID, studioURL,
	)
	if err != nil {
		return err
	}
	existing := map[string]linked{}
	for rows.Next() {
		var name string
		var l linked
		if err := rows.Scan(&name, &l.id, &l.position); err != nil {
			_ = rows.Close()
			return err
		}
		existing[name] = l
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// Drop junction rows whose entity is no longer in the desired set.
	for name, l := range existing {
		if _, keep := desiredSet[name]; keep {
			continue
		}
		if _, err := sess.exec(
			`DELETE FROM `+junctionTable+
				` WHERE scene_id = ? AND site_id = ? AND studio_url = ? AND `+fkCol+` = ?`,
			sceneID, siteID, studioURL, l.id,
		); err != nil {
			return err
		}
		delete(existing, name)
	}

	// Walk desired in input order so newly inserted rowids reflect that order
	// (loadRelation has no ORDER BY for tags/categories and relies on this).
	for _, w := range desired {
		if l, ok := existing[w.name]; ok {
			if withPosition && l.position != w.position {
				if _, err := sess.exec(
					`UPDATE `+junctionTable+
						` SET position = ? WHERE scene_id = ? AND site_id = ? AND studio_url = ? AND `+fkCol+` = ?`,
					w.position, sceneID, siteID, studioURL, l.id,
				); err != nil {
					return err
				}
			}
			continue
		}

		// Resolved through the session cache: names are globally unique per
		// table, so the first lookup in this transaction serves every later
		// scene that uses the same name.
		id, err := sess.entityID(entityTable, w.name)
		if err != nil {
			return err
		}
		if withPosition {
			_, err = sess.exec(
				`INSERT INTO `+junctionTable+` (scene_id, site_id, studio_url, `+fkCol+`, position) VALUES (?,?,?,?,?)`,
				sceneID, siteID, studioURL, id, w.position,
			)
		} else {
			_, err = sess.exec(
				`INSERT INTO `+junctionTable+` (scene_id, site_id, studio_url, `+fkCol+`) VALUES (?,?,?,?)`,
				sceneID, siteID, studioURL, id,
			)
		}
		if err != nil {
			return err
		}
	}

	return nil
}

// syncPriceHistory diffs the desired snapshot list against price_history rows
// already stored for this scene, deleting and inserting only the differences.
// Identity is the full snapshot tuple (date + price fields), so re-saves with
// unchanged history are a single SELECT, and adding one snapshot is a single
// INSERT — instead of the old DELETE-all + reinsert-all pattern.
func syncPriceHistory(sess *saveSession, sc models.Scene) error {
	type key struct {
		date            string
		regular         float64
		discounted      float64
		isFree          int
		isOnSale        int
		discountPercent int
		currency        string
	}
	keyOf := func(p models.PriceSnapshot) key {
		return key{
			date:            timeStr(p.Date),
			regular:         p.Regular,
			discounted:      p.Discounted,
			isFree:          boolInt(p.IsFree),
			isOnSale:        boolInt(p.IsOnSale),
			discountPercent: p.DiscountPercent,
			currency:        p.Currency,
		}
	}

	desired := make(map[key]int, len(sc.PriceHistory))
	for _, p := range sc.PriceHistory {
		desired[keyOf(p)]++
	}

	rows, err := sess.query(`
		SELECT id, date, regular, discounted, is_free, is_on_sale, discount_percent, currency
		FROM price_history WHERE scene_id = ? AND site_id = ? AND studio_url = ?`,
		sc.ID, sc.SiteID, sc.StudioURL,
	)
	if err != nil {
		return err
	}
	type existingRow struct {
		id  int64
		key key
	}
	var existing []existingRow
	for rows.Next() {
		var r existingRow
		if err := rows.Scan(
			&r.id, &r.key.date, &r.key.regular, &r.key.discounted,
			&r.key.isFree, &r.key.isOnSale, &r.key.discountPercent, &r.key.currency,
		); err != nil {
			_ = rows.Close()
			return err
		}
		existing = append(existing, r)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	// For each existing row: if the desired set still wants one, consume it;
	// otherwise the row is no longer needed and is deleted.
	for _, r := range existing {
		if desired[r.key] > 0 {
			desired[r.key]--
			continue
		}
		if _, err := sess.exec(
			`DELETE FROM price_history WHERE id = ?`, r.id,
		); err != nil {
			return err
		}
	}

	// Anything still owed in `desired` represents new snapshots to insert.
	for _, p := range sc.PriceHistory {
		k := keyOf(p)
		if desired[k] <= 0 {
			continue
		}
		desired[k]--
		if _, err := sess.exec(`
			INSERT INTO price_history (scene_id, site_id, studio_url, date, regular, discounted, is_free, is_on_sale, discount_percent, currency)
			VALUES (?,?,?,?,?,?,?,?,?,?)`,
			sc.ID, sc.SiteID, sc.StudioURL, k.date,
			k.regular, k.discounted, k.isFree, k.isOnSale, k.discountPercent, k.currency,
		); err != nil {
			return fmt.Errorf("inserting price history for %s: %w", sc.ID, err)
		}
	}

	return nil
}

// ---- load helpers ----

// loadRelation batch-loads a string relation (performers, tags, or categories)
// for every scene in studioURL and attaches the results.
//
// The names are grouped into JSON arrays in SQL rather than returned one row
// per name. A 59k-scene studio has 1.4M scene_tags rows, and crossing the
// database/sql boundary that many times cost more than the query itself —
// profiling put ~70% of Load in Rows.Next. Grouping returns one row per scene
// instead, and the covering indexes from migration 8 let SQLite stream the
// GROUP BY rather than build a temp B-tree.
//
// Two parallel aggregates are used instead of one array of objects: both are
// fed the same row sequence, so index i in each refers to the same junction
// row, and []string / []int decode far more cheaply than a slice of structs.
// Order is taken from the position column, never from the order rows happen to
// arrive in.
func (s *SQLite) loadRelation(q rowQuerier, studioURL, junctionTable, entityTable, fkCol string, scenes []models.Scene) error {
	if err := validateRelationIDs(junctionTable, entityTable, fkCol); err != nil {
		return err
	}
	if len(scenes) == 0 {
		return nil
	}
	// Index by the composite primary key `(id, site_id)`. Using a struct key
	// instead of a `siteID+":"+id` concatenation avoids collisions if a scraper
	// ever stores IDs containing a colon.
	idx := make(map[sceneKey]int, len(scenes))
	for i, sc := range scenes {
		idx[sceneKey{id: sc.ID, siteID: sc.SiteID}] = i
	}

	rows, err := q.QueryContext(context.Background(), `SELECT j.scene_id, j.site_id,
			json_group_array(e.name), json_group_array(j.position)
		FROM `+junctionTable+` j
		JOIN `+entityTable+` e ON j.`+fkCol+` = e.id
		WHERE j.studio_url = ?
		GROUP BY j.scene_id, j.site_id`, studioURL)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var sceneID, siteID, namesJSON, positionsJSON string
		if err := rows.Scan(&sceneID, &siteID, &namesJSON, &positionsJSON); err != nil {
			return err
		}
		i, ok := idx[sceneKey{id: sceneID, siteID: siteID}]
		if !ok {
			continue
		}
		names, err := orderedNames(namesJSON, positionsJSON)
		if err != nil {
			return fmt.Errorf("decoding %s for scene %s: %w", junctionTable, sceneID, err)
		}
		switch junctionTable {
		case "scene_performers":
			scenes[i].Performers = names
		case "scene_tags":
			scenes[i].Tags = names
		case "scene_categories":
			scenes[i].Categories = names
		}
	}
	return rows.Err()
}

// orderedNames decodes the two parallel JSON aggregates and returns the names
// sorted by their stored position.
func orderedNames(namesJSON, positionsJSON string) ([]string, error) {
	var names []string
	if err := json.Unmarshal([]byte(namesJSON), &names); err != nil {
		return nil, err
	}
	var positions []int
	if err := json.Unmarshal([]byte(positionsJSON), &positions); err != nil {
		return nil, err
	}
	if len(positions) != len(names) {
		return nil, fmt.Errorf("aggregate length mismatch: %d names, %d positions", len(names), len(positions))
	}
	// Already ordered in the common case — the covering index feeds rows in
	// position order — so check before paying for a sort.
	if sort.IntsAreSorted(positions) {
		return names, nil
	}
	order := make([]int, len(names))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(a, b int) bool { return positions[order[a]] < positions[order[b]] })
	out := make([]string, len(names))
	for i, o := range order {
		out[i] = names[o]
	}
	return out, nil
}

func (s *SQLite) loadExternalIDs(q rowQuerier, studioURL string, scenes []models.Scene) error {
	if len(scenes) == 0 {
		return nil
	}
	idx := make(map[sceneKey]int, len(scenes))
	for i, sc := range scenes {
		idx[sceneKey{id: sc.ID, siteID: sc.SiteID}] = i
	}

	rows, err := q.QueryContext(context.Background(), `
		SELECT scene_id, site_id, source, external_id
		FROM scene_external_ids WHERE studio_url = ?`, studioURL)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var sceneID, siteID, source, externalID string
		if err := rows.Scan(&sceneID, &siteID, &source, &externalID); err != nil {
			return err
		}
		i, ok := idx[sceneKey{id: sceneID, siteID: siteID}]
		if !ok {
			continue
		}
		if scenes[i].ExternalIDs == nil {
			scenes[i].ExternalIDs = map[string]string{}
		}
		scenes[i].ExternalIDs[source] = externalID
	}
	return rows.Err()
}

func (s *SQLite) loadPriceHistory(q rowQuerier, studioURL string, scenes []models.Scene) error {
	if len(scenes) == 0 {
		return nil
	}
	idx := make(map[sceneKey]int, len(scenes))
	for i, sc := range scenes {
		idx[sceneKey{id: sc.ID, siteID: sc.SiteID}] = i
	}

	rows, err := q.QueryContext(context.Background(), `
		SELECT ph.id, ph.scene_id, ph.site_id, ph.date, ph.regular, ph.discounted,
		       ph.is_free, ph.is_on_sale, ph.discount_percent, ph.currency
		FROM price_history ph
		JOIN scenes sc ON ph.scene_id = sc.id AND ph.site_id = sc.site_id AND ph.studio_url = sc.studio_url
		WHERE sc.studio_url = ?`, studioURL)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	type snap struct {
		id int64
		p  models.PriceSnapshot
	}
	perScene := make(map[int][]snap)
	for rows.Next() {
		var rowID int64
		var sceneID, siteID, dateStr string
		var p models.PriceSnapshot
		var isFree, isOnSale int
		if err := rows.Scan(&rowID, &sceneID, &siteID, &dateStr,
			&p.Regular, &p.Discounted, &isFree, &isOnSale, &p.DiscountPercent, &p.Currency); err != nil {
			return err
		}
		var parseErr error
		p.Date, parseErr = parseStr(dateStr)
		if parseErr != nil {
			return fmt.Errorf("parsing price_history date for %s: %w", sceneID, parseErr)
		}
		p.IsFree = isFree != 0
		p.IsOnSale = isOnSale != 0
		if i, ok := idx[sceneKey{id: sceneID, siteID: siteID}]; ok {
			perScene[i] = append(perScene[i], snap{rowID, p})
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	// Ordered here, not by SQL: an ORDER BY over every price row forces a temp
	// B-tree, and (date, id) keeps two same-second snapshots in insertion order.
	for i, snaps := range perScene {
		sort.SliceStable(snaps, func(a, b int) bool {
			if !snaps[a].p.Date.Equal(snaps[b].p.Date) {
				return snaps[a].p.Date.Before(snaps[b].p.Date)
			}
			return snaps[a].id < snaps[b].id
		})
		for _, sn := range snaps {
			scenes[i].PriceHistory = append(scenes[i].PriceHistory, sn.p)
		}
	}
	return nil
}

func scanScene(rows *sql.Rows) (models.Scene, error) {
	var sc models.Scene
	var (
		dateStr         string
		lowestPriceDate sql.NullString
		firstSeenAt     string
		scrapedAt       string
		deletedAt       sql.NullString
	)
	err := rows.Scan(
		&sc.ID, &sc.SiteID, &sc.StudioURL, &sc.Title, &sc.URL,
		&dateStr, &sc.Description, &sc.Thumbnail, &sc.Preview,
		&sc.Director, &sc.Studio,
		&sc.Series, &sc.SeriesPart,
		&sc.Duration, &sc.Resolution, &sc.Width, &sc.Height, &sc.Format,
		&sc.Views, &sc.Likes, &sc.Comments,
		&sc.LowestPrice, &lowestPriceDate, &firstSeenAt, &scrapedAt, &deletedAt,
		&sc.DetailMissing,
	)
	if err != nil {
		return sc, err
	}
	if sc.Date, err = parseStr(dateStr); err != nil {
		return sc, fmt.Errorf("parsing date for %s: %w", sc.ID, err)
	}
	if sc.FirstSeenAt, err = parseStr(firstSeenAt); err != nil {
		return sc, fmt.Errorf("parsing first_seen_at for %s: %w", sc.ID, err)
	}
	if sc.ScrapedAt, err = parseStr(scrapedAt); err != nil {
		return sc, fmt.Errorf("parsing scraped_at for %s: %w", sc.ID, err)
	}
	if sc.LowestPriceDate, err = parseStrPtr(lowestPriceDate); err != nil {
		return sc, fmt.Errorf("parsing lowest_price_date for %s: %w", sc.ID, err)
	}
	if sc.DeletedAt, err = parseStrPtr(deletedAt); err != nil {
		return sc, fmt.Errorf("parsing deleted_at for %s: %w", sc.ID, err)
	}
	return sc, nil
}

// ---- time / encoding helpers ----

func timeStr(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func timePtrStr(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return t.UTC().Format(time.RFC3339)
}

func parseStr(s string) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	return time.Parse(time.RFC3339, s)
}

func parseStrPtr(s sql.NullString) (*time.Time, error) {
	if !s.Valid || s.String == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, s.String)
	if err != nil {
		return nil, err
	}
	if t.IsZero() {
		return nil, nil
	}
	return &t, nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// unmarshalStrings decodes a JSON array of strings, returning nil for empty/null arrays.
func unmarshalStrings(s string) ([]string, error) {
	if s == "" || s == "[]" || s == "null" {
		return nil, nil
	}
	var result []string
	if err := json.Unmarshal([]byte(s), &result); err != nil {
		return nil, err
	}
	return result, nil
}

// UnreferencedVocabulary counts entity rows no scene links to any more, per
// table.
//
// Save deletes a scene's junction rows but never the `performers` / `tags` /
// `categories` rows they pointed at, because the entity may still be shared
// with another studio and proving otherwise costs a scan. Over years of
// re-scrapes those accumulate: a parser that briefly truncated tag names leaves
// its mistakes in the vocabulary long after the junction rows are corrected.
//
// Deliberately not folded into Save. Each query walks the whole junction table,
// and Save is the hot path an incremental scrape runs per studio — the whole
// point of its content-hash short-circuit is not to touch 1.4M junction rows to
// record one new scene. This is maintenance, so it runs when asked.
// SceneCounts returns the number of live scenes per studio URL, keyed the same
// way Load and Save key: canonical URLs, as stored.
//
// Soft-deleted scenes are excluded. They are still rows, but they represent
// scenes the site no longer publishes, and counting them would make a database
// look ahead of a JSON file that never recorded them. TorrentKey is no studio,
// so its scenes are left out too.
func (s *SQLite) SceneCounts() (map[string]int, error) {
	rows, err := s.db.Query(`SELECT studio_url, COUNT(*) FROM scenes WHERE deleted_at IS NULL AND studio_url <> ? GROUP BY studio_url`, TorrentKey.url)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	counts := map[string]int{}
	for rows.Next() {
		var url string
		var n int
		if err := rows.Scan(&url, &n); err != nil {
			return nil, err
		}
		counts[url] = n
	}
	return counts, rows.Err()
}

// LiveSceneRefs streams the studio URL, site ID and ID of every live scene,
// one row at a time and in no particular order. Soft-deleted scenes are
// skipped, and so are those of TorrentKey. It reads no other column, so a store of millions of scenes costs
// one table scan and no per-studio loads; fn returning an error stops it.
func (s *SQLite) LiveSceneRefs(fn func(studioURL, siteID, id string) error) error {
	rows, err := s.db.Query(`SELECT studio_url, site_id, id FROM scenes WHERE deleted_at IS NULL AND studio_url <> ?`, TorrentKey.url)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var u, site, id string
		if err := rows.Scan(&u, &site, &id); err != nil {
			return err
		}
		if err := fn(u, site, id); err != nil {
			return err
		}
	}
	return rows.Err()
}

// JunctionTablesMissingCascade names the junction tables lacking the
// ON DELETE CASCADE foreign key to scenes that Save's hard delete relies on.
func (s *SQLite) JunctionTablesMissingCascade() ([]string, error) {
	var missing []string
	for _, t := range []string{"scene_performers", "scene_tags", "scene_categories", "scene_external_ids"} {
		var n int
		err := s.db.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_list(?)
			WHERE "table" = 'scenes' AND on_delete = 'CASCADE'`, t).Scan(&n)
		if err != nil {
			return nil, fmt.Errorf("reading foreign keys of %s: %w", t, err)
		}
		if n == 0 {
			missing = append(missing, t)
		}
	}
	return missing, nil
}

func (s *SQLite) UnreferencedVocabulary() (map[string]int, error) {
	out := make(map[string]int, len(vocabularyTables))
	for _, t := range vocabularyTables {
		var n int
		q := fmt.Sprintf(`SELECT COUNT(*) FROM %s WHERE id NOT IN (SELECT %s FROM %s)`,
			t.entity, t.fk, t.junction)
		if err := s.db.QueryRow(q).Scan(&n); err != nil {
			return nil, fmt.Errorf("counting unreferenced %s: %w", t.entity, err)
		}
		out[t.entity] = n
	}
	return out, nil
}

// PruneVocabulary deletes the rows UnreferencedVocabulary counts, returning how
// many went per table. It is safe to run at any time: a row with no junction
// row is unreachable from every scene, so nothing observable changes.
func (s *SQLite) PruneVocabulary() (map[string]int, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	out := make(map[string]int, len(vocabularyTables))
	for _, t := range vocabularyTables {
		q := fmt.Sprintf(`DELETE FROM %s WHERE id NOT IN (SELECT %s FROM %s)`,
			t.entity, t.fk, t.junction)
		res, err := tx.Exec(q)
		if err != nil {
			return nil, fmt.Errorf("pruning %s: %w", t.entity, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, fmt.Errorf("counting pruned %s: %w", t.entity, err)
		}
		out[t.entity] = int(n)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}

// vocabularyTables lists the shared entity tables and the junction column that
// references each.
var vocabularyTables = []struct{ entity, junction, fk string }{
	{"performers", "scene_performers", "performer_id"},
	{"tags", "scene_tags", "tag_id"},
	{"categories", "scene_categories", "category_id"},
}
