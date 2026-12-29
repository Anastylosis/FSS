package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// Footprint is what the store holds for one studio. See fss forget.
type Footprint struct {
	Studio         *models.Studio
	Files          int
	Scenes         int
	SoftDeleted    int
	PriceSnapshots int
	Runs           int
	// Torrents counts the stored torrents; only TorrentKey has any.
	Torrents int
}

// Present reports whether the store holds anything at all for the studio.
func (f Footprint) Present() bool {
	return f.Studio != nil || f.Files > 0 || f.Scenes > 0 || f.Runs > 0 || f.Torrents > 0
}

// Footprint counts what the database holds for key.
func (s *SQLite) Footprint(key StudioKey) (Footprint, error) {
	var fp Footprint
	var st models.Studio
	var addedAt string
	var last sql.NullString
	err := s.db.QueryRow(`SELECT url, site_id, COALESCE(name, ''), added_at, last_scraped_at FROM studios WHERE url = ?`, key.url).
		Scan(&st.URL, &st.SiteID, &st.Name, &addedAt, &last)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fp, err
	default:
		if st.AddedAt, err = parseStr(addedAt); err != nil {
			return fp, fmt.Errorf("parsing added_at for %s: %w", st.URL, err)
		}
		if st.LastScrapedAt, err = parseStrPtr(last); err != nil {
			return fp, fmt.Errorf("parsing last_scraped_at for %s: %w", st.URL, err)
		}
		fp.Studio = &st
	}
	if key == TorrentKey {
		fp.Studio = nil // no studio; only an older fss can have written the row
	}
	if err := s.db.QueryRow(`SELECT COUNT(*), COUNT(deleted_at) FROM scenes WHERE studio_url = ?`, key.url).
		Scan(&fp.Scenes, &fp.SoftDeleted); err != nil {
		return fp, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM price_history WHERE (scene_id, site_id, studio_url) IN
		(SELECT id, site_id, studio_url FROM scenes WHERE studio_url = ?)`, key.url).Scan(&fp.PriceSnapshots); err != nil {
		return fp, err
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM scrape_runs WHERE studio_url = ?`, key.url).Scan(&fp.Runs); err != nil {
		return fp, err
	}
	fp.Torrents, err = torrentCount(s.db, key)
	return fp, err
}

// Fingerprint changes whenever the scenes, studio row or run history stored for key change:
// fss forget compares it under the studio lock with the state it put in the
// trash, so a scrape that saved in between is never deleted untrashed.
func (s *SQLite) Fingerprint(key StudioKey) (string, error) {
	rows, err := s.db.Query(`SELECT id, site_id, scraped_at, COALESCE(deleted_at, ''), COALESCE(content_hash, ''),
		COALESCE(first_seen_at, '') FROM scenes WHERE studio_url = ?`, key.url)
	if err != nil {
		return "", err
	}
	var lines []string
	for rows.Next() {
		var a, b, c, d, e, f string
		if err := rows.Scan(&a, &b, &c, &d, &e, &f); err != nil {
			_ = rows.Close()
			return "", err
		}
		lines = append(lines, fmt.Sprintf("%q %q %s %s %s %s", a, b, c, d, e, f))
	}
	if err := rows.Close(); err != nil {
		return "", err
	}
	sort.Strings(lines)
	h := sha256.New()
	for _, l := range lines {
		_, _ = fmt.Fprintln(h, l)
	}
	fp, err := s.Footprint(key)
	if err != nil {
		return "", err
	}
	if fp.Studio != nil {
		_, _ = fmt.Fprintf(h, "studio %q %q %s %v\n", fp.Studio.Name, fp.Studio.SiteID,
			timeStr(fp.Studio.AddedAt), timePtrStr(fp.Studio.LastScrapedAt))
	}
	_, _ = fmt.Fprintf(h, "%d %d\n", fp.Scenes, fp.PriceSnapshots)
	var maxRun int64
	if err := s.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM scrape_runs WHERE studio_url = ?`, key.url).Scan(&maxRun); err != nil {
		return "", err
	}
	_, _ = fmt.Fprintf(h, "runs %d %d\n", fp.Runs, maxRun)
	if fp.Torrents > 0 {
		torrents, err := s.Torrents()
		if err != nil {
			return "", err
		}
		for _, t := range torrents {
			_, _ = fmt.Fprintf(h, "torrent %q %q\n", t.ID, t.Data)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// StoredKeys lists every studio the database holds anything for: a studios
// row, scenes, run history or data from torrents. A stored URL that is not canonical is an error,
// because no key could reach its rows.
func (s *SQLite) StoredKeys() ([]StudioKey, error) {
	query := `SELECT url FROM studios WHERE url <> ? UNION SELECT studio_url FROM scenes
		UNION SELECT studio_url FROM scrape_runs`
	args := []any{TorrentKey.url}
	if n, err := torrentCount(s.db, TorrentKey); err != nil {
		return nil, err
	} else if n > 0 {
		query, args = query+` UNION SELECT ?`, append(args, TorrentKey.url)
	}
	rows, err := s.db.Query(query+` ORDER BY 1`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StudioKey
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		k := KeyFor(u)
		if k.url != u {
			return nil, fmt.Errorf("stored studio URL %q is not canonical (expected %q); run `fss doctor`", u, k.url)
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// studioRowQueries delete a studio's scenes, their relations and its studios
// row. The junction tables would follow scenes through their cascade FKs; they
// are deleted by studio_url as well so a database whose FKs were lost keeps no
// orphans. price_history has no FK, and nothing references studios.
var studioRowQueries = []string{
	`DELETE FROM price_history WHERE (scene_id, site_id, studio_url) IN
	   (SELECT id, site_id, studio_url FROM scenes WHERE studio_url = ?)`,
	`DELETE FROM scene_performers WHERE studio_url = ?`,
	`DELETE FROM scene_tags WHERE studio_url = ?`,
	`DELETE FROM scene_categories WHERE studio_url = ?`,
	`DELETE FROM scene_external_ids WHERE studio_url = ?`,
	`DELETE FROM scenes WHERE studio_url = ?`,
}

const deleteStudioRow = `DELETE FROM studios WHERE url = ?`

// Forget deletes everything stored for key in one transaction: the rows of
// studioRowQueries, the run history, and the run acknowledgement and in-flight
// mark where their tables exist.
func (s *SQLite) Forget(key StudioKey) error {
	return s.forget(key, nil)
}

// ForgetRecorded is Forget that also writes rec as the studio's forgotten
// record in the same transaction, so the record exists exactly when the
// delete happened.
func (s *SQLite) ForgetRecorded(key StudioKey, rec ForgottenRecord) error {
	return s.forget(key, &rec)
}

func (s *SQLite) forget(key StudioKey, rec *ForgottenRecord) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	qs := append(append([]string(nil), studioRowQueries...), `DELETE FROM scrape_runs WHERE studio_url = ?`, deleteStudioRow)
	for _, q := range qs {
		if _, err := tx.Exec(q, key.url); err != nil {
			return fmt.Errorf("forgetting %s: %w", key.url, err)
		}
	}
	if n, err := torrentCount(tx, key); err != nil {
		return err
	} else if n > 0 {
		if _, err := tx.Exec(`DELETE FROM torrents`); err != nil {
			return fmt.Errorf("forgetting %s: %w", key.url, err)
		}
	}
	if ok, err := tableExists(tx, runAcksName); err != nil {
		return err
	} else if ok {
		if _, err := tx.Exec(`DELETE FROM run_acks WHERE studio_url = ?`, key.url); err != nil {
			return fmt.Errorf("forgetting %s: %w", key.url, err)
		}
	}
	if err := clearInFlight(tx, key); err != nil {
		return fmt.Errorf("forgetting %s: %w", key.url, err)
	}
	if rec != nil {
		if err := recordForgotten(tx, key, *rec); err != nil {
			return fmt.Errorf("recording the forget of %s: %w", key.url, err)
		}
	}
	return tx.Commit()
}

type queryRower interface {
	QueryRow(query string, args ...any) *sql.Row
}

func tableExists(q queryRower, name string) (bool, error) {
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0, err
}

// syncFile is replaced in tests to fail after the copy exists.
var syncFile = func(f *os.File) error { return f.Sync() }

// BackupTo writes a consistent copy of the database to path, which must not
// exist, with SQLite's own VACUUM INTO, and syncs it to disk. A copy that
// fails or is cancelled is removed.
func (s *SQLite) BackupTo(ctx context.Context, path string) (err error) {
	defer func() {
		if err != nil {
			_ = os.Remove(path)
		}
	}()
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, path); err != nil {
		return fmt.Errorf("copying database: %w", err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := syncFile(f); err != nil {
		_ = f.Close()
		return fmt.Errorf("syncing database copy: %w", err)
	}
	if err := f.Close(); err != nil {
		return err
	}
	SyncDir(filepath.Dir(path))
	return nil
}

// checkpointWait bounds the final checkpoint: a reader holding an old
// snapshot would otherwise keep it waiting for the connection's full busy
// timeout.
const checkpointWait = 250 * time.Millisecond

// ErrCheckpointBusy: the checkpoint could not finish because another
// connection is reading the database.
var ErrCheckpointBusy = errors.New("another program is reading the database, so its file could not be shrunk now")

// Vacuum rebuilds the database file so space freed by deletes is returned to
// the filesystem.
func (s *SQLite) Vacuum(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `VACUUM`); err != nil {
		return fmt.Errorf("vacuuming database: %w", err)
	}
	// In WAL mode the file only shrinks once the log is folded back in.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("checkpointing database: %w", err)
	}
	defer func() { _ = conn.Close() }()
	var prev int
	if err := conn.QueryRowContext(ctx, `PRAGMA busy_timeout`).Scan(&prev); err != nil {
		return fmt.Errorf("checkpointing database: %w", err)
	}
	if _, err := conn.ExecContext(ctx, fmt.Sprintf(`PRAGMA busy_timeout = %d`, checkpointWait.Milliseconds())); err != nil {
		return fmt.Errorf("checkpointing database: %w", err)
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), fmt.Sprintf(`PRAGMA busy_timeout = %d`, prev))
	}()
	var busy, logFrames, done int
	if err := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &done); err != nil {
		return fmt.Errorf("checkpointing database: %w", err)
	}
	if busy != 0 || done < logFrames {
		return ErrCheckpointBusy
	}
	return nil
}

// SyncDir makes new or removed directory entries durable. Best effort:
// Windows cannot open a directory for Sync.
func SyncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}

// StudioFile is one JSON file in a flat store's directory.
type StudioFile struct {
	Path string
	// StudioURL is the file's own studioUrl, as written.
	StudioURL string
	ModTime   time.Time
}

// FlatIndex maps every studio in a flat store's directory to its files. A
// studio can have several: variant spellings of its URL and a pre-hash legacy
// name. Skipped names the .json files that are not readable studio files.
type FlatIndex struct {
	files map[StudioKey][]StudioFile
	// unowned files parse but name no studioUrl; Load still reads one that
	// sits at a studio's canonical or legacy name as that studio's.
	unowned map[string]StudioFile
	Skipped []string
	// seen is every *.json read, by path, so Refresh re-reads only what changed.
	seen map[string]seenFile
}

type seenFile struct {
	size int64
	mod  time.Time
	file StudioFile
	// kind: owned, unowned or skipped.
	kind int
}

const (
	seenOwned = iota
	seenUnowned
	seenSkipped
)

// Keys lists the studios the index found files for, sorted.
func (idx FlatIndex) Keys() []StudioKey {
	out := make([]StudioKey, 0, len(idx.files))
	for k := range idx.files {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].url < out[j].url })
	return out
}

// Unowned lists the files that parse as studio files but name no studio,
// sorted.
func (idx FlatIndex) Unowned() []string {
	out := make([]string, 0, len(idx.unowned))
	for p := range idx.unowned {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

// Index reads every *.json in the directory without changing anything, unlike
// Load, which renames a variant file onto the canonical name. A file from a
// newer fss is an error: it could be trashed but not restored.
func (f *Flat) Index() (FlatIndex, error) {
	return f.scan(nil)
}

// Refresh is Index that re-reads only the files that are new, or whose size or
// modification time changed, since the last Index or Refresh.
func (f *Flat) Refresh() (FlatIndex, error) {
	f.mu.Lock()
	prev := f.index
	f.mu.Unlock()
	return f.scan(prev)
}

func (f *Flat) scan(prev *FlatIndex) (FlatIndex, error) {
	idx := FlatIndex{files: map[StudioKey][]StudioFile{}, unowned: map[string]StudioFile{}, seen: map[string]seenFile{}}
	entries, err := os.ReadDir(f.dir)
	if errors.Is(err, fs.ErrNotExist) {
		return idx, nil
	}
	if err != nil {
		return idx, err
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		path := filepath.Join(f.dir, e.Name())
		var size int64
		var mod time.Time
		if info, err := e.Info(); err == nil {
			size, mod = info.Size(), info.ModTime()
		}
		sf, ok := seenFile{}, false
		if prev != nil && prev.seen != nil {
			sf, ok = prev.seen[path]
			ok = ok && sf.size == size && sf.mod.Equal(mod)
		}
		if !ok {
			if sf, err = readIndexed(path, size, mod); err != nil {
				return idx, err
			}
		}
		idx.seen[path] = sf
		switch sf.kind {
		case seenSkipped:
			idx.Skipped = append(idx.Skipped, path)
		case seenUnowned:
			idx.unowned[path] = sf.file
		default:
			key := KeyFor(sf.file.StudioURL)
			idx.files[key] = append(idx.files[key], sf.file)
		}
	}
	f.mu.Lock()
	f.index = &idx
	f.mu.Unlock()
	return idx, nil
}

func readIndexed(path string, size int64, mod time.Time) (seenFile, error) {
	sf := seenFile{size: size, mod: mod, kind: seenSkipped}
	data, err := os.ReadFile(path)
	if err != nil {
		return sf, nil
	}
	var probe struct {
		SchemaVersion int                `json:"schemaVersion"`
		StudioURL     string             `json:"studioUrl"`
		Scenes        *[]json.RawMessage `json:"scenes"`
	}
	if json.Unmarshal(data, &probe) != nil || probe.Scenes == nil {
		return sf, nil
	}
	if probe.SchemaVersion > models.StoreSchemaVersion {
		return sf, fmt.Errorf("%s was written with store schema v%d but this build understands up to v%d — upgrade fss",
			path, probe.SchemaVersion, models.StoreSchemaVersion)
	}
	sf.file = StudioFile{Path: path, StudioURL: probe.StudioURL, ModTime: mod}
	sf.kind = seenOwned
	if probe.StudioURL == "" {
		sf.kind = seenUnowned
	}
	return sf, nil
}

// StudioFiles lists the files holding key: those naming it, plus an unnamed
// file at its canonical or legacy name, which Load would read as its own. It
// reads the directory once per Flat (see Index) and re-checks the canonical
// name, the one a concurrent Save writes.
func (f *Flat) StudioFiles(key StudioKey) ([]StudioFile, error) {
	f.mu.Lock()
	idx := f.index
	f.mu.Unlock()
	if idx == nil {
		fresh, err := f.Index()
		if err != nil {
			return nil, err
		}
		idx = &fresh
	}
	out := append([]StudioFile(nil), idx.files[key]...)
	for _, p := range []string{f.jsonPath(key.url), f.legacyJSONPath(key.url)} {
		if sf, ok := idx.unowned[p]; ok && p != "" {
			out = append(out, sf)
		}
	}
	canonical := f.jsonPath(key.url)
	for _, sf := range out {
		if sf.Path == canonical {
			return out, nil
		}
	}
	info, err := os.Stat(canonical)
	if err != nil {
		return out, nil
	}
	data, err := os.ReadFile(canonical)
	if err != nil {
		return nil, err
	}
	var sf struct {
		StudioURL string `json:"studioUrl"`
	}
	if json.Unmarshal(data, &sf) == nil && (sf.StudioURL == "" || KeyFor(sf.StudioURL) == key) {
		out = append(out, StudioFile{Path: canonical, StudioURL: sf.StudioURL, ModTime: info.ModTime()})
	}
	return out, nil
}

// Footprint counts what the directory holds for key: its files and, from
// runs, its run history.
func (f *Flat) Footprint(runs []RunRecord, key StudioKey) (Footprint, error) {
	var fp Footprint
	files, err := f.StudioFiles(key)
	if err != nil {
		return fp, err
	}
	for _, sf := range files {
		var file models.StudioFile
		data, err := os.ReadFile(sf.Path)
		if err != nil {
			return fp, err
		}
		if err := json.Unmarshal(data, &file); err != nil {
			return fp, fmt.Errorf("parsing %s: %w", sf.Path, err)
		}
		fp.Files++
		for _, sc := range file.Scenes {
			fp.Scenes++
			if sc.DeletedAt != nil {
				fp.SoftDeleted++
			}
			fp.PriceSnapshots += len(sc.PriceHistory)
		}
	}
	for _, r := range runs {
		if r.StudioURL == key.url {
			fp.Runs++
		}
	}
	return fp, nil
}

// Forget removes every file holding the studio, then its run-log lines,
// acknowledgement and in-flight mark. Variants go first and the canonical file last, so an
// interruption never leaves only an older variant for Load to promote; the run
// history goes last, so a studio that still has a file is also one that still
// has its runs. The .lock sidecar stays: another process may hold it, and on
// Windows a held one cannot be deleted.
func (f *Flat) Forget(key StudioKey) error {
	files, err := f.StudioFiles(key)
	if err != nil {
		return err
	}
	canonical := f.jsonPath(key.url)
	sort.SliceStable(files, func(i, j int) bool { return files[j].Path == canonical && files[i].Path != canonical })
	for _, sf := range files {
		if err := os.Remove(sf.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	SyncDir(f.dir)
	f.mu.Lock()
	if f.index != nil {
		delete(f.index.files, key)
		for _, sf := range files {
			delete(f.index.unowned, sf.Path)
			delete(f.index.seen, sf.Path)
		}
	}
	f.mu.Unlock()
	if err := f.dropRuns(func(r RunRecord) bool { return r.StudioURL == key.url }); err != nil {
		return fmt.Errorf("removing run history: %w", err)
	}
	if err := f.dropRunAck(key); err != nil {
		return err
	}
	return f.ClearInFlight(key)
}

// dropRuns rewrites the run log without the runs drop matches, under the same
// locks RecordRun takes.
func (f *Flat) dropRuns(drop func(RunRecord) bool) error {
	path := f.runLogPath()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	runLogMu.Lock()
	defer runLogMu.Unlock()
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	runs, skipped, err := readRunLog(path)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	dropped := 0
	for _, r := range runs {
		if drop(r) {
			dropped++
			continue
		}
		b, err := json.Marshal(r)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	if dropped == 0 && skipped == 0 {
		return nil
	}
	return writeFileAtomic(path, buf.Bytes())
}
