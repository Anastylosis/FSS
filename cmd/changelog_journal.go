package cmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/internal/store"
)

// An import writes each scene to a journal beside the changelog, before it
// changes the scene and again when it knows what landed. The end of the run
// moves the settled entries into the changelog. A scene without the second
// line stays in the journal and counts as an interrupted import.

func journalFile(changelog string) string { return changelog + ".journal" }

// journalLine is one line of the journal. The last line of a key holds.
type journalLine struct {
	Key     string          `json:"key"`
	Settled bool            `json:"settled,omitempty"`
	Entry   json.RawMessage `json:"entry,omitempty"` // none: nothing changed
}

// journaled is what the lines of one key say.
type journaled struct {
	key     string
	raw     json.RawMessage
	settled bool
}

// changelogMu serialises writers within one process; the file lock covers
// other processes.
var changelogMu sync.Mutex

func lockChangelog(ctx context.Context, path string) (func(), error) {
	changelogMu.Lock()
	l, err := store.LockFile(ctx, path+".lock", path)
	if err != nil {
		changelogMu.Unlock()
		return nil, err
	}
	return func() { _ = l.Close(); changelogMu.Unlock() }, nil
}

// changelogWriter records the scenes of one run.
type changelogWriter struct {
	dir  string
	name string

	run     string
	n       int
	open    string        // key of the scene that is being changed
	pending []journalLine // could not be written
	wrote   bool
}

func (w *changelogWriter) path() string { return filepath.Join(w.dir, w.name) }

func (w *changelogWriter) newKey() string {
	if w.run == "" {
		w.run = rand.Text()[:10]
	}
	w.n++
	return fmt.Sprintf("%s-%d", w.run, w.n)
}

// intend records what is about to be done to a scene. After an error nothing
// may be done.
func (w *changelogWriter) intend(ctx context.Context, e changelogEntry) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	key := w.newKey()
	if err := w.append(ctx, journalLine{Key: key, Entry: raw}); err != nil {
		return err
	}
	w.open = key
	return nil
}

// settle records what was done, nil for nothing.
func (w *changelogWriter) settle(ctx context.Context, e *changelogEntry) error {
	line := journalLine{Key: w.open, Settled: true}
	if e != nil {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		line.Entry = raw
		if line.Key == "" {
			line.Key = w.newKey()
		}
	}
	w.open = ""
	if line.Key == "" {
		return nil
	}
	err := w.append(ctx, line)
	if err != nil {
		w.pending = append(w.pending, line)
	} else if e != nil {
		w.wrote = true
	}
	return err
}

// leave records e as an interrupted import: what became of the scene is not
// known.
func (w *changelogWriter) leave(ctx context.Context, e changelogEntry) error {
	key := w.open
	w.open = ""
	raw, err := json.Marshal(e)
	if err != nil || key == "" {
		return err
	}
	w.wrote = true // by intend, if this fails
	return w.append(ctx, journalLine{Key: key, Entry: raw})
}

func (w *changelogWriter) append(ctx context.Context, lines ...journalLine) error {
	if err := os.MkdirAll(w.dir, 0o750); err != nil {
		return fmt.Errorf("creating changelog directory %s: %w", w.dir, err)
	}
	ctx, cancel := finishing(ctx, readBackTimeout)
	defer cancel()
	unlock, err := lockChangelog(ctx, w.path())
	if err != nil {
		return err
	}
	defer unlock()
	return appendJournal(w.path(), lines)
}

// flush retries what could not be written and moves the journal into the
// changelog.
func (w *changelogWriter) flush(ctx context.Context) error {
	if len(w.pending) > 0 {
		if err := w.append(ctx, w.pending...); err != nil {
			return err
		}
		w.pending, w.wrote = nil, true
	}
	if w.n == 0 {
		return nil
	}
	ctx, cancel := finishing(ctx, readBackTimeout)
	defer cancel()
	unlock, err := lockChangelog(ctx, w.path())
	if err != nil {
		return err
	}
	defer unlock()
	_, err = foldJournal(w.path(), nil)
	return err
}

func appendJournal(path string, lines []journalLine) error {
	var buf bytes.Buffer
	for _, l := range lines {
		raw, err := json.Marshal(l)
		if err != nil {
			return err
		}
		// The line break comes first too, in case the last line was cut off.
		buf.WriteByte('\n')
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	f, err := os.OpenFile(journalFile(path), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// readJournal returns what the journal says of each scene, in the order the
// scenes were begun. A line that was cut off is passed over.
func readJournal(path string) ([]journaled, error) {
	data, err := os.ReadFile(journalFile(path))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []journaled
	at := map[string]int{}
	for line := range bytes.Lines(data) {
		var l journalLine
		if json.Unmarshal(line, &l) != nil || l.Key == "" {
			continue
		}
		i, ok := at[l.Key]
		if !ok {
			i = len(out)
			at[l.Key] = i
			out = append(out, journaled{key: l.Key})
		}
		out[i].raw, out[i].settled = l.Entry, l.Settled
	}
	return slices.DeleteFunc(out, func(j journaled) bool { return j.settled && j.raw == nil }), nil
}

// foldJournal moves the settled entries of the journal into the changelog, and
// the interrupted ones that also returns true for. The caller holds the lock.
// It returns all entries of the changelog.
func foldJournal(path string, also func(json.RawMessage) bool) ([]json.RawMessage, error) {
	entries, err := readJournal(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", journalFile(path), err)
	}
	existing, err := readChangelogRaw(path)
	if err != nil {
		return nil, err
	}
	var add []json.RawMessage
	var keep []journalLine
	for _, j := range entries {
		switch {
		case j.settled:
			add = append(add, j.raw)
		case also != nil && also(j.raw):
			add = append(add, interruptedEntry(j.raw))
		default:
			keep = append(keep, journalLine{Key: j.key, Entry: j.raw})
		}
	}
	if add = notIn(existing, add); len(add) > 0 {
		existing = append(existing, add...)
		if err := writeChangelogRaw(path, existing); err != nil {
			return nil, err
		}
	}
	if len(keep) == 0 {
		if err := os.Remove(journalFile(path)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		return existing, nil
	}
	var buf bytes.Buffer
	for _, l := range keep {
		raw, err := json.Marshal(l)
		if err != nil {
			return nil, err
		}
		buf.Write(raw)
		buf.WriteByte('\n')
	}
	return existing, writeFileAtomic(journalFile(path), buf.Bytes(), 0o600)
}

// notIn drops what a run that was killed between writing the changelog and
// removing the journal has moved already.
func notIn(existing, add []json.RawMessage) []json.RawMessage {
	if len(add) == 0 {
		return nil
	}
	compact := func(raw json.RawMessage) string {
		var e changelogEntry
		if json.Unmarshal(raw, &e) != nil {
			return string(raw)
		}
		return e.sceneKey() + " " + e.Timestamp.Format(time.RFC3339Nano)
	}
	have := map[string]bool{}
	for _, raw := range existing {
		have[compact(raw)] = true
	}
	return slices.DeleteFunc(add, func(raw json.RawMessage) bool { return have[compact(raw)] })
}

func interruptedEntry(raw json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return raw
	}
	fields["interrupted"] = json.RawMessage("true")
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

// readChangelogRaw keeps entries raw, so that fields written by a newer build
// survive a rewrite. A corrupt file is moved aside.
func readChangelogRaw(path string) ([]json.RawMessage, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading changelog %s: %w", path, err)
	}
	var existing []json.RawMessage
	if err := json.Unmarshal(data, &existing); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%s.json", strings.TrimSuffix(path, ".json"), time.Now().UTC().Format("20060102-150405"))
		if renameErr := os.Rename(path, backup); renameErr != nil {
			return nil, fmt.Errorf("changelog %s is corrupt and could not be backed up to %s: %w", path, backup, renameErr)
		}
		fmt.Fprintf(os.Stderr, "warning: changelog %s was corrupt (%v); backed up to %s and starting fresh\n", path, err, backup)
		return nil, nil
	}
	return existing, nil
}

func writeChangelogRaw(path string, entries []json.RawMessage) error {
	out, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, out, 0o600)
}

func changelogExists(path string) bool {
	for _, p := range []string{path, journalFile(path)} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			return true
		}
	}
	return false
}

// loadChangelog returns the entries of the changelog and its journal, oldest
// first. It writes nothing.
func loadChangelog(path string) ([]changelogEntry, error) {
	changelogMu.Lock() // Windows cannot replace a file that is being read
	defer changelogMu.Unlock()
	// The journal first: a run that ends in between moves entries from it to
	// the changelog.
	open, err := readJournal(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", journalFile(path), err)
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading changelog %s: %w", path, err)
	}
	if err != nil && len(open) == 0 {
		return nil, fmt.Errorf("no changelog at %s — `fss stash import --apply` writes it", path)
	}
	var raws []json.RawMessage
	if len(data) > 0 {
		if err := json.Unmarshal(data, &raws); err != nil {
			return nil, fmt.Errorf("parsing changelog %s: %w", path, err)
		}
	}
	var add []json.RawMessage
	for _, j := range open {
		if j.settled {
			add = append(add, j.raw)
		} else {
			add = append(add, interruptedEntry(j.raw))
		}
	}
	raws = append(raws, notIn(raws, add)...)
	entries := make([]changelogEntry, len(raws))
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &entries[i]); err != nil {
			return nil, fmt.Errorf("parsing changelog %s: %w", path, err)
		}
		entries[i].index = i
		entries[i].StashSceneID = entries[i].sceneKey()
	}
	return entries, nil
}
