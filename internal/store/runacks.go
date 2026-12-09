package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// RunAckName is the flat store's run acknowledgements, one JSON object per
// studio in out_dir. Like RunLogName its extension keeps it out of *.json scans.
const RunAckName = "fss-run-acks.jsonl"

// RunAck records that the operator has seen a studio's flagged run history.
// Flags are the doctor flags standing at that moment and Through the start of
// the studio's newest run then; what is recorded after Through is not covered.
type RunAck struct {
	StudioURL string    `json:"studioUrl"`
	Through   time.Time `json:"through"`
	At        time.Time `json:"at"`
	Flags     []string  `json:"flags"`
}

func (f *Flat) runAckPath() string { return filepath.Join(f.dir, RunAckName) }

// AckRuns stores the acknowledgement for key, replacing any earlier one.
func (f *Flat) AckRuns(key StudioKey, ack RunAck) error {
	ack.StudioURL = key.url
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return fmt.Errorf("creating output dir: %w", err)
	}
	path := f.runAckPath()
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()

	acks, err := readRunAcks(path)
	if err != nil {
		return err
	}
	acks[key.url] = ack
	return writeRunAcks(path, acks)
}

// RestoreRunAck stores ack for key only if none exists, checking and writing
// under the file's lock so an acknowledgement made meanwhile is never replaced.
// It reports whether it wrote.
func (f *Flat) RestoreRunAck(key StudioKey, ack RunAck) (bool, error) {
	ack.StudioURL = key.url
	if err := os.MkdirAll(f.dir, 0o755); err != nil {
		return false, fmt.Errorf("creating output dir: %w", err)
	}
	path := f.runAckPath()
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return false, err
	}
	defer func() { _ = lock.Close() }()
	acks, err := readRunAcks(path)
	if err != nil {
		return false, err
	}
	if _, ok := acks[key.url]; ok {
		return false, nil
	}
	acks[key.url] = ack
	return true, writeRunAcks(path, acks)
}

// dropRunAck removes the acknowledgement for key. A missing file is left
// missing, with no lock sidecar made for it.
func (f *Flat) dropRunAck(key StudioKey) error {
	path := f.runAckPath()
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	lock, err := lockFile(path + ".lock")
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	acks, err := readRunAcks(path)
	if err != nil {
		return err
	}
	if _, ok := acks[key.url]; !ok {
		return nil
	}
	delete(acks, key.url)
	return writeRunAcks(path, acks)
}

// RunAcks returns every stored acknowledgement, ordered by studio.
func (f *Flat) RunAcks() ([]RunAck, error) {
	m, err := readRunAcks(f.runAckPath())
	if err != nil {
		return nil, err
	}
	return sortedAcks(m), nil
}

func sortedAcks(m map[string]RunAck) []RunAck {
	out := make([]RunAck, 0, len(m))
	for _, a := range m {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StudioURL < out[j].StudioURL })
	return out
}

// readRunAcks skips unreadable lines: a lost acknowledgement only makes doctor
// flag the studio again.
func readRunAcks(path string) (map[string]RunAck, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]RunAck{}, nil
	}
	if err != nil {
		return nil, err
	}
	m := map[string]RunAck{}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		var a RunAck
		if len(bytes.TrimSpace(line)) == 0 || json.Unmarshal(line, &a) != nil || a.StudioURL == "" {
			continue
		}
		m[a.StudioURL] = a
	}
	return m, nil
}

func writeRunAcks(path string, m map[string]RunAck) error {
	data, err := encodeRunAcks(m)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}

func encodeRunAcks(m map[string]RunAck) ([]byte, error) {
	var buf bytes.Buffer
	for _, a := range sortedAcks(m) {
		b, err := json.Marshal(a)
		if err != nil {
			return nil, err
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	return buf.Bytes(), nil
}

// run_acks is created on first use rather than by a numbered migration: a
// migration would make older builds refuse the database, and they have no use
// for the table. It is deliberately not in expectedTables.
const runAcksName = "run_acks"

const runAcksTable = `CREATE TABLE IF NOT EXISTS run_acks (
    studio_url TEXT PRIMARY KEY,
    through    TEXT NOT NULL,
    acked_at   TEXT NOT NULL,
    flags      TEXT NOT NULL
)`

// AckRuns stores the acknowledgement for key, replacing any earlier one.
func (s *SQLite) AckRuns(key StudioKey, ack RunAck) error {
	return ackRuns(s.db, key, ack)
}

func ackRuns(q execQuerier, key StudioKey, ack RunAck) error {
	flags, err := json.Marshal(ack.Flags)
	if err != nil {
		return err
	}
	if _, err := q.Exec(runAcksTable); err != nil {
		return err
	}
	_, err = q.Exec(`INSERT INTO run_acks (studio_url, through, acked_at, flags) VALUES (?,?,?,?)
		ON CONFLICT(studio_url) DO UPDATE SET through = excluded.through, acked_at = excluded.acked_at, flags = excluded.flags`,
		key.url, timeStr(ack.Through), timeStr(ack.At), string(flags))
	return err
}

// RunAcks returns every stored acknowledgement, ordered by studio.
func (s *SQLite) RunAcks() ([]RunAck, error) {
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='run_acks'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(`SELECT studio_url, through, acked_at, flags FROM run_acks ORDER BY studio_url`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunAck
	for rows.Next() {
		var a RunAck
		var through, at, flags string
		if err := rows.Scan(&a.StudioURL, &through, &at, &flags); err != nil {
			return nil, err
		}
		if a.Through, err = parseStr(through); err != nil {
			return nil, fmt.Errorf("parsing acknowledgement time: %w", err)
		}
		if a.At, err = parseStr(at); err != nil {
			return nil, fmt.Errorf("parsing acknowledgement time: %w", err)
		}
		if err := json.Unmarshal([]byte(flags), &a.Flags); err != nil {
			return nil, fmt.Errorf("parsing acknowledged flags: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
