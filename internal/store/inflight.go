package store

import (
	"bytes"
	"database/sql"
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

// InFlightName is the flat store's in-flight marks, one JSON object per studio
// in out_dir. Like RunLogName its extension keeps it out of *.json scans.
const InFlightName = "fss-in-flight.jsonl"

// InFlightTable is the SQLite first-use table holding the marks; tests that
// list the database's tables exempt it.
const InFlightTable = "scrapes_in_flight"

// InFlightMark names a studio whose scrape started and did not finish a
// complete traversal: its stored scenes may be only the newest ones.
type InFlightMark struct {
	StudioURL string    `json:"studioUrl"`
	Since     time.Time `json:"since"`
}

func (f *Flat) inFlightPath() string { return filepath.Join(f.dir, InFlightName) }

// MarkInFlight records key as in flight and reports whether it already was,
// in one locked edit. An existing mark keeps its time.
func (f *Flat) MarkInFlight(key StudioKey, at time.Time) (bool, error) {
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return false, fmt.Errorf("creating output dir: %w", err)
	}
	was := false
	err := f.editInFlight(func(m map[string]InFlightMark) bool {
		if _, ok := m[key.url]; ok {
			was = true
			return false
		}
		m[key.url] = InFlightMark{StudioURL: key.url, Since: at.UTC()}
		return true
	}, false)
	return was, err
}

// ClearInFlight removes key's mark. A missing file stays missing.
func (f *Flat) ClearInFlight(key StudioKey) error {
	return f.editInFlight(func(m map[string]InFlightMark) bool {
		if _, ok := m[key.url]; !ok {
			return false
		}
		delete(m, key.url)
		return true
	}, true)
}

// editInFlight rewrites the file under its lock when edit reports a change;
// an emptied file is removed. onlyIfPresent skips a missing file without
// making its lock.
func (f *Flat) editInFlight(edit func(map[string]InFlightMark) bool, onlyIfPresent bool) error {
	path := f.inFlightPath()
	if onlyIfPresent {
		if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
			return nil
		}
	}
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	m, err := readInFlight(path)
	if err != nil {
		return err
	}
	if !edit(m) {
		return nil
	}
	if len(m) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	var buf bytes.Buffer
	for _, mk := range sortedMarks(m) {
		b, err := json.Marshal(mk)
		if err != nil {
			return err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return writeFileAtomic(path, buf.Bytes())
}

// InFlight reports whether key carries a mark.
func (f *Flat) InFlight(key StudioKey) (bool, error) {
	m, err := readInFlight(f.inFlightPath())
	if err != nil {
		return false, err
	}
	_, ok := m[key.url]
	return ok, nil
}

// InFlightStudios returns every mark, ordered by studio.
func (f *Flat) InFlightStudios() ([]InFlightMark, error) {
	m, err := readInFlight(f.inFlightPath())
	if err != nil {
		return nil, err
	}
	return sortedMarks(m), nil
}

// Studio is always nil for the flat store, which keeps no studio rows.
func (f *Flat) Studio(StudioKey) (*models.Studio, error) { return nil, nil }

func sortedMarks(m map[string]InFlightMark) []InFlightMark {
	out := make([]InFlightMark, 0, len(m))
	for _, mk := range m {
		out = append(out, mk)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StudioURL < out[j].StudioURL })
	return out
}

// readInFlight skips unreadable lines: a lost mark costs only the repair walk.
func readInFlight(path string) (map[string]InFlightMark, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]InFlightMark{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]InFlightMark{}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var mk InFlightMark
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &mk) != nil || mk.StudioURL == "" {
			continue
		}
		m[mk.StudioURL] = mk
	}
	return m, nil
}

// scrapes_in_flight is created on first use, like run_acks: a migration would
// make older builds refuse the database, and they have no use for the table.
const inFlightTable = `CREATE TABLE IF NOT EXISTS scrapes_in_flight (
    studio_url TEXT PRIMARY KEY,
    since      TEXT NOT NULL
)`

// MarkInFlight records key as in flight and reports whether it already was.
// An existing mark keeps its time.
func (s *SQLite) MarkInFlight(key StudioKey, at time.Time) (bool, error) {
	if _, err := s.db.Exec(inFlightTable); err != nil {
		return false, err
	}
	res, err := s.db.Exec(`INSERT INTO scrapes_in_flight (studio_url, since) VALUES (?, ?) ON CONFLICT(studio_url) DO NOTHING`,
		key.url, timeStr(at.UTC()))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 0, err
}

// ClearInFlight removes key's mark, creating nothing.
func (s *SQLite) ClearInFlight(key StudioKey) error {
	return clearInFlight(s.db, key)
}

func clearInFlight(q execQuerier, key StudioKey) error {
	if ok, err := tableExists(q, InFlightTable); err != nil || !ok {
		return err
	}
	_, err := q.Exec(`DELETE FROM scrapes_in_flight WHERE studio_url = ?`, key.url)
	return err
}

// InFlight reports whether key carries a mark.
func (s *SQLite) InFlight(key StudioKey) (bool, error) {
	if ok, err := tableExists(s.db, InFlightTable); err != nil || !ok {
		return false, err
	}
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM scrapes_in_flight WHERE studio_url = ?`, key.url).Scan(&n)
	return n > 0, err
}

// InFlightStudios returns every mark, ordered by studio.
func (s *SQLite) InFlightStudios() ([]InFlightMark, error) {
	if ok, err := tableExists(s.db, InFlightTable); err != nil || !ok {
		return nil, err
	}
	rows, err := s.db.Query(`SELECT studio_url, since FROM scrapes_in_flight ORDER BY studio_url`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []InFlightMark
	for rows.Next() {
		var mk InFlightMark
		var since string
		if err := rows.Scan(&mk.StudioURL, &since); err != nil {
			return nil, err
		}
		if mk.Since, err = parseStr(since); err != nil {
			return nil, fmt.Errorf("parsing in-flight time for %s: %w", mk.StudioURL, err)
		}
		out = append(out, mk)
	}
	return out, rows.Err()
}

// Studio returns key's studio row, or nil when there is none.
func (s *SQLite) Studio(key StudioKey) (*models.Studio, error) {
	var st models.Studio
	var addedAt string
	var last sql.NullString
	err := s.db.QueryRow(`SELECT url, site_id, COALESCE(name, ''), added_at, last_scraped_at FROM studios WHERE url = ?`, key.url).
		Scan(&st.URL, &st.SiteID, &st.Name, &addedAt, &last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if st.AddedAt, err = parseStr(addedAt); err != nil {
		return nil, fmt.Errorf("parsing added_at for %s: %w", st.URL, err)
	}
	if st.LastScrapedAt, err = parseStrPtr(last); err != nil {
		return nil, fmt.Errorf("parsing last_scraped_at for %s: %w", st.URL, err)
	}
	return &st, nil
}
