package store

import (
	"bytes"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"
)

const torrentURL = "https://torrents.invalid"

// TorrentKey is the reserved key of the torrent data, to lock, forget and
// restore it. It is no studio: every list of studios leaves it out, and .invalid
// never resolves.
var TorrentKey = KeyFor(torrentURL)

// ErrTorrentKey is returned for an attempt to treat TorrentKey as a studio.
var ErrTorrentKey = errors.New(torrentURL + " is reserved for data from torrents and is not a studio")

// Torrent is one stored torrent. The store does not look into Data.
type Torrent struct {
	ID   string          `json:"id"`
	Data json.RawMessage `json:"data"`
}

// torrentJSON is the form in the trash. Base64 marks a damaged row, whose ID and
// data are kept byte by byte.
type torrentJSON struct {
	ID     string          `json:"id"`
	Data   json.RawMessage `json:"data"`
	Base64 bool            `json:"base64,omitempty"`
}

// MarshalJSON accepts any Data, because a damaged row must reach the trash too.
func (t Torrent) MarshalJSON() ([]byte, error) {
	if plain, err := json.Marshal(t.Data); err == nil && t.Data != nil && bytes.Equal(plain, t.Data) && utf8.Valid(plain) && utf8.ValidString(t.ID) {
		return json.Marshal(torrentJSON{ID: t.ID, Data: t.Data})
	}
	data, err := json.Marshal([]byte(t.Data))
	if err != nil {
		return nil, err
	}
	return json.Marshal(torrentJSON{ID: base64.StdEncoding.EncodeToString([]byte(t.ID)), Data: data, Base64: true})
}

// UnmarshalJSON reads what MarshalJSON wrote, also when it was indented.
func (t *Torrent) UnmarshalJSON(b []byte) error {
	var in torrentJSON
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	if !in.Base64 {
		var data bytes.Buffer
		if err := json.Compact(&data, in.Data); err != nil {
			return err
		}
		t.ID, t.Data = in.ID, data.Bytes()
		return nil
	}
	id, err := base64.StdEncoding.DecodeString(in.ID)
	if err != nil {
		return err
	}
	var data []byte
	if err := json.Unmarshal(in.Data, &data); err != nil {
		return err
	}
	t.ID, t.Data = string(id), data
	return nil
}

// torrentsName is created on first use, like run_acks: a migration would make
// older builds refuse the database, and they have no use for the table.
const torrentsName = "torrents"

const torrentsTable = `CREATE TABLE IF NOT EXISTS torrents (
    id   TEXT PRIMARY KEY,
    data TEXT NOT NULL
)`

// Torrents returns the stored torrents in a fixed order. It makes no table.
func (s *SQLite) Torrents() ([]Torrent, error) {
	if ok, err := tableExists(s.db, torrentsName); err != nil || !ok {
		return nil, err
	}
	return readTorrents(s.db)
}

func readTorrents(q interface {
	Query(query string, args ...any) (*sql.Rows, error)
}) ([]Torrent, error) {
	rows, err := q.Query(`SELECT id, data FROM torrents ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Torrent
	for rows.Next() {
		var t Torrent
		var data string
		if err := rows.Scan(&t.ID, &data); err != nil {
			return nil, err
		}
		t.Data = json.RawMessage(data)
		out = append(out, t)
	}
	return out, rows.Err()
}

// SaveTorrents replaces all stored torrents, in one transaction. As with Save,
// what is not passed is deleted and unchanged rows are not written. The caller
// holds the lock of TorrentKey.
func (s *SQLite) SaveTorrents(torrents []Torrent) error {
	for attempt := 0; ; attempt++ {
		err := s.saveTorrentsOnce(torrents)
		if err == nil || !isBusy(err) || attempt >= len(saveBackoff) {
			return err
		}
		time.Sleep(saveBackoff[attempt])
	}
}

func (s *SQLite) saveTorrentsOnce(torrents []Torrent) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := saveTorrentsTx(tx, torrents); err != nil {
		return err
	}
	return tx.Commit()
}

func saveTorrentsTx(tx *sql.Tx, torrents []Torrent) error {
	if _, err := tx.Exec(torrentsTable); err != nil {
		return err
	}
	old, err := readTorrents(tx)
	if err != nil {
		return err
	}
	stored := make(map[string]string, len(old))
	for _, t := range old {
		stored[t.ID] = string(t.Data)
	}
	for _, t := range torrents {
		if was, ok := stored[t.ID]; !ok || was != string(t.Data) {
			if _, err := tx.Exec(`INSERT INTO torrents (id, data) VALUES (?, ?)
				ON CONFLICT(id) DO UPDATE SET data = excluded.data`, t.ID, string(t.Data)); err != nil {
				return fmt.Errorf("storing torrent %s: %w", t.ID, err)
			}
		}
		delete(stored, t.ID)
	}
	for id := range stored {
		if _, err := tx.Exec(`DELETE FROM torrents WHERE id = ?`, id); err != nil {
			return err
		}
	}
	return nil
}

// torrentCount is the number of stored torrents for TorrentKey, and zero for any
// other key or without the table.
func torrentCount(q queryRower, key StudioKey) (int, error) {
	if key != TorrentKey {
		return 0, nil
	}
	if ok, err := tableExists(q, torrentsName); err != nil || !ok {
		return 0, err
	}
	var n int
	err := q.QueryRow(`SELECT COUNT(*) FROM torrents`).Scan(&n)
	return n, err
}

// SaveTorrents is SQLite.SaveTorrents inside the transaction.
func (r *RestoreTx) SaveTorrents(torrents []Torrent) error {
	if err := r.check(TorrentKey); err != nil {
		return err
	}
	return saveTorrentsTx(r.tx, torrents)
}
