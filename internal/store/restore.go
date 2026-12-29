package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/Anastylosis/FSS/models"
)

// ErrStudioPresent: the studio was in the database when its restore began.
var ErrStudioPresent = errors.New("the studio is in the database")

// RestoreTx writes one studio's restore in a single transaction. Its methods
// accept only the studio the restore is for.
type RestoreTx struct {
	s   *SQLite
	tx  *sql.Tx
	key StudioKey
}

// Restore runs fn on one write transaction for key and commits once, when fn
// returns nil. It returns ErrStudioPresent without calling fn when the
// database holds a studios row, a scene or torrent data for key: restore never writes
// over a studio. A studios row for TorrentKey does not count, since it says
// nothing. Anything else fn returns rolls back everything it wrote.
func (s *SQLite) Restore(key StudioKey, fn func(*RestoreTx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var present bool
	if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM studios WHERE url = ? AND url <> ?) OR EXISTS(SELECT 1 FROM scenes WHERE studio_url = ?)`,
		key.url, TorrentKey.url, key.url).Scan(&present); err != nil {
		return err
	}
	if n, err := torrentCount(tx, key); err != nil {
		return err
	} else if present || n > 0 {
		return ErrStudioPresent
	}
	// A mark made since the forget describes no scrape of what fn restores;
	// fn puts back the one the forgotten studio carried.
	if err := clearInFlight(tx, key); err != nil {
		return err
	}
	if err := fn(&RestoreTx{s: s, tx: tx, key: key}); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *RestoreTx) check(key StudioKey) error {
	if key != r.key {
		return fmt.Errorf("restoring %s cannot write %s", r.key.url, key.url)
	}
	return nil
}

// Forgotten is the studio's forgotten record, as Forgotten reads it.
func (r *RestoreTx) Forgotten() (ForgottenRecord, bool, error) {
	m, err := readForgotten(r.tx, r.key.url)
	rec, ok := m[r.key.url]
	return rec, ok, err
}

// Load is SQLite.Load inside the transaction.
func (r *RestoreTx) Load(key StudioKey) ([]models.Scene, error) {
	if err := r.check(key); err != nil {
		return nil, err
	}
	return r.s.loadFrom(context.Background(), r.tx, key.url)
}

// Save is SQLite.Save inside the transaction.
func (r *RestoreTx) Save(key StudioKey, scenes []models.Scene) error {
	if err := r.check(key); err != nil {
		return err
	}
	if err := validateScenes(scenes); err != nil {
		return err
	}
	return saveTx(r.tx, key.url, scenes)
}

// UpsertStudio is SQLite.UpsertStudio inside the transaction.
func (r *RestoreTx) UpsertStudio(key StudioKey, studio models.Studio) error {
	if err := r.check(key); err != nil {
		return err
	}
	return upsertStudio(r.tx, key, studio)
}

// MergeRuns is SQLite.MergeRuns inside the transaction.
func (r *RestoreTx) MergeRuns(runs []RunRecord) (int, error) {
	return mergeRunsTx(r.tx, r.key, runs)
}

// RestoreAck stores ack unless the studio has an acknowledgement.
func (r *RestoreTx) RestoreAck(ack RunAck) error {
	if ok, err := tableExists(r.tx, runAcksName); err != nil {
		return err
	} else if ok {
		var n int
		if err := r.tx.QueryRow(`SELECT COUNT(*) FROM run_acks WHERE studio_url = ?`, r.key.url).Scan(&n); err != nil || n > 0 {
			return err
		}
	}
	return ackRuns(r.tx, r.key, ack)
}

// ClearForgotten deletes the studio's forgotten record.
func (r *RestoreTx) ClearForgotten() error {
	return clearForgotten(r.tx, r.key)
}

// MarkInFlight records the studio as in flight since the given time: the
// forgotten studio was cut off, so it is still partial.
func (r *RestoreTx) MarkInFlight(since time.Time) error {
	if _, err := r.tx.Exec(inFlightTable); err != nil {
		return err
	}
	_, err := r.tx.Exec(`INSERT OR REPLACE INTO scrapes_in_flight (studio_url, since) VALUES (?, ?)`, r.key.url, timeStr(since.UTC()))
	return err
}
