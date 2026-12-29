package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/Anastylosis/FSS/models"
)

// TorrentSiteID is the site ID of the scenes made from torrents.
const TorrentSiteID = "torrent"

const torrentURL = "https://torrents.invalid"

// TorrentKey is the reserved key of those scenes. It is no studio: it has no
// studios row, every list of studios leaves it out, and .invalid never resolves.
var TorrentKey = KeyFor(torrentURL)

// ErrTorrentKey is returned for an attempt to treat TorrentKey as a studio.
var ErrTorrentKey = errors.New(torrentURL + " is reserved for data from torrents and is not a studio")

// TorrentFile says which video a scene under TorrentKey describes. One without
// a scene records that torrents have the video and do not describe it.
type TorrentFile struct {
	Name   string `json:"name"` // NFC
	Size   int64  `json:"size"`
	Status string `json:"status"`
	TorrentDetails
}

// TorrentDetails is what the scene cannot hold; torrentscene.Record explains it.
type TorrentDetails struct {
	Pack          bool     `json:"pack,omitempty"`
	NameOnly      bool     `json:"nameOnly,omitempty"`
	Shared        bool     `json:"shared,omitempty"`
	SiteStudio    bool     `json:"siteStudio,omitempty"`
	DurationExact bool     `json:"durationExact,omitempty"`
	Possible      []string `json:"possible,omitempty"`
	Ambiguous     []string `json:"ambiguous,omitempty"`
	Sources       []string `json:"sources,omitempty"`
}

// SceneID is the ID of the scene that describes the file.
func (f TorrentFile) SceneID() string {
	sum := sha256.Sum256([]byte(norm.NFC.String(f.Name) + "\x00" + strconv.FormatInt(f.Size, 10)))
	return hex.EncodeToString(sum[:])[:32]
}

// torrentFilesName is created on first use, like run_acks: a migration would
// make older builds refuse the database, and they have no use for the table.
const torrentFilesName = "torrent_files"

const torrentFilesTable = `CREATE TABLE IF NOT EXISTS torrent_files (
    scene_id TEXT PRIMARY KEY,
    name     TEXT NOT NULL,
    size     INTEGER NOT NULL,
    status   TEXT NOT NULL,
    details  TEXT NOT NULL DEFAULT '{}'
)`

// Torrents returns the files and scenes made from torrents, read as one
// snapshot. Both are empty when nothing was imported; no table is made.
func (s *SQLite) Torrents() ([]TorrentFile, []models.Scene, error) {
	ctx := context.Background()
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return nil, nil, err
	}
	defer func() { _, _ = conn.ExecContext(ctx, "ROLLBACK") }()

	var n int
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, torrentFilesName).Scan(&n); err != nil || n == 0 {
		return nil, nil, err
	}
	rows, err := conn.QueryContext(ctx, `SELECT name, size, status, details FROM torrent_files ORDER BY scene_id`)
	if err != nil {
		return nil, nil, err
	}
	files, err := scanTorrentFiles(rows)
	if err != nil || len(files) == 0 {
		return nil, nil, err
	}
	scenes, err := s.loadFrom(ctx, conn, TorrentKey.url)
	return files, scenes, err
}

func scanTorrentFiles(rows *sql.Rows) ([]TorrentFile, error) {
	defer func() { _ = rows.Close() }()
	var out []TorrentFile
	for rows.Next() {
		var f TorrentFile
		var details string
		if err := rows.Scan(&f.Name, &f.Size, &f.Status, &details); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(details), &f.TorrentDetails); err != nil {
			return nil, fmt.Errorf("parsing the torrent data of scene %s: %w", f.SceneID(), err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SaveTorrents replaces all files and scenes made from torrents, in one
// transaction. As with Save, what is not passed is deleted and unchanged rows
// are not written. The caller holds the lock of TorrentKey.
func (s *SQLite) SaveTorrents(files []TorrentFile, scenes []models.Scene) error {
	for attempt := 0; ; attempt++ {
		err := s.saveTorrentsOnce(files, scenes)
		if err == nil || !isBusy(err) || attempt >= len(saveBackoff) {
			return err
		}
		time.Sleep(saveBackoff[attempt])
	}
}

func (s *SQLite) saveTorrentsOnce(files []TorrentFile, scenes []models.Scene) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := saveTorrentsTx(tx, files, scenes); err != nil {
		return err
	}
	return tx.Commit()
}

func saveTorrentsTx(tx *sql.Tx, files []TorrentFile, scenes []models.Scene) error {
	if err := validateScenes(scenes); err != nil {
		return err
	}
	if _, err := tx.Exec(torrentFilesTable); err != nil {
		return err
	}
	stored := map[string]string{}
	rows, err := tx.Query(`SELECT scene_id, status || details FROM torrent_files`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, rest string
		if err := rows.Scan(&id, &rest); err != nil {
			_ = rows.Close()
			return err
		}
		stored[id] = rest
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}

	keep := map[string]bool{}
	for _, f := range files {
		id := f.SceneID()
		keep[id] = true
		details, err := json.Marshal(f.TorrentDetails)
		if err != nil {
			return err
		}
		if rest, ok := stored[id]; ok && rest == f.Status+string(details) {
			continue
		}
		// The ID stands for the name and the size.
		if _, err := tx.Exec(`INSERT INTO torrent_files (scene_id, name, size, status, details) VALUES (?,?,?,?,?)
			ON CONFLICT(scene_id) DO UPDATE SET status = excluded.status, details = excluded.details`,
			id, norm.NFC.String(f.Name), f.Size, f.Status, string(details)); err != nil {
			return fmt.Errorf("storing a file of a torrent: %w", err)
		}
	}
	for id := range stored {
		if !keep[id] {
			if _, err := tx.Exec(`DELETE FROM torrent_files WHERE scene_id = ?`, id); err != nil {
				return err
			}
		}
	}
	return saveTx(tx, TorrentKey.url, scenes)
}

// torrentFileCount is the number of rows in torrent_files for TorrentKey, and
// zero for any other key or without the table.
func torrentFileCount(q queryRower, key StudioKey) (int, error) {
	if key != TorrentKey {
		return 0, nil
	}
	if ok, err := tableExists(q, torrentFilesName); err != nil || !ok {
		return 0, err
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM torrent_files`).Scan(&n)
	return n, err
}

// SaveTorrents is SQLite.SaveTorrents inside the transaction.
func (r *RestoreTx) SaveTorrents(files []TorrentFile, scenes []models.Scene) error {
	if err := r.check(TorrentKey); err != nil {
		return err
	}
	return saveTorrentsTx(r.tx, files, scenes)
}
