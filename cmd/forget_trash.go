package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/output"
)

// trashLayout names a trash folder: UTC, sortable, no colons (Windows).
const trashLayout = "20060102T150405Z"

const (
	trashManifestName = "manifest.json"
	trashStudiosDir   = "studios"
	trashFilesDir     = "files"
	trashDatabaseName = "fss.db"
	// trashRemovedName lists the studios whose delete began, one URL per line,
	// and "done <url>" once it finished.
	trashRemovedName = "removed.log"
	// trashRestoringName lists the studios a flat-store restore began and, once
	// done, finished.
	trashRestoringName = "restoring.log"
)

// runCount is how many run records the trash holds for the studio.
func (e trashStudio) runCount() int {
	if e.RunCount > 0 {
		return e.RunCount
	}
	return len(e.Runs)
}

// trashManifestVersion is the manifest layout this build writes and reads.
const trashManifestVersion = 1

// trashManifest describes one trash folder. It is written after every studio
// file, so a folder without one was never complete and nothing was removed
// for it.
type trashManifest struct {
	Version   int            `json:"version"`
	CreatedAt time.Time      `json:"createdAt"`
	Store     forgetStoreRef `json:"store"`
	All       bool           `json:"all"`
	Database  string         `json:"database,omitempty"`
	// Reason is empty for a forget and trashFullScrape for a copy of a studio
	// that lost only some of its scenes.
	Reason  string        `json:"reason,omitempty"`
	Studios []trashStudio `json:"studios"`
}

// trashStudio is one forgotten studio. Paths are relative to the folder.
type trashStudio struct {
	URL            string            `json:"url"`
	Studio         *models.Studio    `json:"studio,omitempty"`
	Scenes         int               `json:"scenes"`
	SoftDeleted    int               `json:"softDeleted"`
	PriceSnapshots int               `json:"priceSnapshots"`
	Files          []string          `json:"files,omitempty"`
	Exports        []string          `json:"exports,omitempty"`
	Runs           []store.RunRecord `json:"runs,omitempty"`
	// RunCount is how many runs the database copy holds for the studio, which
	// --all keeps there instead of in Runs.
	RunCount int `json:"runCount,omitempty"`
	// Ack is the studio's doctor acknowledgement, put back by restore unless
	// one exists by then.
	Ack *store.RunAck `json:"ack,omitempty"`
	// InFlight is when the studio's interrupted-scrape mark was set. Restore
	// sets it again, since the studio is as partial as it was; trash without
	// it restores unmarked.
	InFlight *time.Time `json:"inFlight,omitempty"`
	// Torrents is what store.TorrentKey holds; --all keeps it in the database
	// copy and only counts it here.
	Torrents     []store.Torrent `json:"torrents,omitempty"`
	TorrentCount int             `json:"torrentCount,omitempty"`
	// Retrashed: the studio changed after the database copy, so its JSON file
	// here, not the copy, is what restore uses.
	Retrashed bool `json:"retrashed,omitempty"`
	// Removed: the studio was deleted. Restore skips entries without it.
	Removed bool `json:"removed,omitempty"`
}

func makeTrashDir(root string, now time.Time) (string, error) {
	var created []string
	for d := root; ; d = filepath.Dir(d) {
		if _, err := os.Stat(d); err == nil || filepath.Dir(d) == d {
			break
		}
		created = append(created, d)
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", fmt.Errorf("creating trash folder: %w", err)
	}
	// Each new directory is an entry in its parent, up to the first that existed.
	for _, d := range created {
		forgetSyncDir(filepath.Dir(d))
	}
	base := now.UTC().Format(trashLayout)
	for i := 1; i < 1000; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		dir := filepath.Join(root, name)
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			return dir, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("creating trash folder: %w", err)
		}
	}
	return "", fmt.Errorf("creating trash folder: too many in %s for %s", root, base)
}

func parseTrashName(name string) (time.Time, bool) {
	base := name
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		if _, err := strconv.Atoi(name[i+1:]); err == nil {
			base = name[:i]
		}
	}
	t, err := time.Parse(trashLayout, base)
	return t, err == nil
}

// sweepTrash removes trash folders whose name dates them more than
// forgetTrashMaxAge before now. Anything else in root is left alone.
func sweepTrash(root string, now time.Time) []string {
	swept := []string{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return swept
	}
	for _, e := range entries {
		t, ok := parseTrashName(e.Name())
		if !e.IsDir() || !ok || now.Sub(t) <= forgetTrashMaxAge {
			continue
		}
		if os.RemoveAll(filepath.Join(root, e.Name())) == nil {
			swept = append(swept, e.Name())
		}
	}
	return swept
}

// writeDurable replaces path atomically, fsyncs it and keeps mtime when set:
// fss import orders files by modification time.
func writeDurable(path string, data []byte, mtime time.Time) error {
	return writeDurableMode(path, data, mtime, true)
}

// writeDurableNew is writeDurable that never replaces: a file already at path
// is left alone and the error satisfies errors.Is(err, fs.ErrExist).
func writeDurableNew(path string, data []byte, mtime time.Time) error {
	return writeDurableMode(path, data, mtime, false)
}

func writeDurableMode(path string, data []byte, mtime time.Time, replace bool) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".fss-tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if replace {
		if err := renameOver(name, path); err != nil {
			return err
		}
	} else if err := linkNew(name, path); err != nil {
		return err
	}
	if !mtime.IsZero() {
		_ = os.Chtimes(path, mtime, mtime)
	}
	store.SyncDir(filepath.Dir(path))
	return nil
}

// osLink is a seam for tests that need the no-hard-link fallback.
var osLink = os.Link

// linkNew publishes the synced temp file at path without replacing anything:
// a hard link, or where the filesystem has none (FAT, some network shares) an
// empty exclusive placeholder that the temp file is then renamed over, so the
// name is empty for an instant or complete, never partial.
func linkNew(tmp, path string) error {
	err := osLink(tmp, path)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return err
	}
	if err := renameOver(tmp, path); err != nil {
		_ = os.Remove(path)
		return err
	}
	store.SyncDir(filepath.Dir(path))
	return nil
}

// renameOver is os.Rename that waits out a reader: Windows refuses to replace
// a file while anyone (another fss, a virus scanner) has it open.
func renameOver(from, to string) error {
	err := os.Rename(from, to)
	for wait := 5 * time.Millisecond; err != nil && runtime.GOOS == "windows" && wait < time.Second; wait *= 2 {
		time.Sleep(wait)
		err = os.Rename(from, to)
	}
	return err
}

func writeManifest(dir string, m trashManifest) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeDurable(filepath.Join(dir, trashManifestName), append(data, '\n'), time.Time{})
}

func readManifest(dir string) (trashManifest, error) {
	var m trashManifest
	data, err := os.ReadFile(filepath.Join(dir, trashManifestName))
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("reading %s: %w", filepath.Join(dir, trashManifestName), err)
	}
	return m, nil
}

// appendLine durably appends one line to a log file in the trash folder.
func appendLine(dir, name, line string) error {
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	store.SyncDir(dir)
	return nil
}

// markRemoving durably records, before its delete, that url is being removed.
// A one-line append keeps this cheap for --all, where the manifest is large.
func markRemoving(dir, url string) error { return appendLine(dir, trashRemovedName, url) }

// markRemoved records that url's delete finished. A studio with a start line
// and no such line may or may not have been deleted.
func markRemoved(dir, url string) error {
	return appendLine(dir, trashRemovedName, removedDonePrefix+url)
}

const removedDonePrefix = "done "

type removeState int

const (
	removeUnmarked removeState = iota
	removeStarted
	removeDone
)

func readRemoving(dir string) map[string]removeState {
	out := map[string]removeState{}
	data, err := os.ReadFile(filepath.Join(dir, trashRemovedName))
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(data), "\n") {
		if l = strings.TrimSpace(l); l == "" {
			continue
		}
		if u, ok := strings.CutPrefix(l, removedDonePrefix); ok {
			out[u] = removeDone
		} else if out[l] != removeDone {
			out[l] = removeStarted
		}
	}
	return out
}

const (
	restoringPrefix = "restoring "
	restoredPrefix  = "restored "
)

// markRestoring durably records, before a flat-store restore writes anything,
// that url is being put back; markRestored clears it.
func markRestoring(dir, url string, at time.Time) error {
	return appendLine(dir, trashRestoringName, restoringPrefix+at.UTC().Format(time.RFC3339Nano)+" "+url)
}

func markRestored(dir, url string) error {
	return appendLine(dir, trashRestoringName, restoredPrefix+url)
}

// readRestoring returns the studios whose restore began and did not finish.
// The time on the line is for people reading the log.
func readRestoring(dir string) map[string]bool {
	out := map[string]bool{}
	data, err := os.ReadFile(filepath.Join(dir, trashRestoringName))
	if err != nil {
		return out
	}
	for _, l := range strings.Split(string(data), "\n") {
		if rest, ok := strings.CutPrefix(strings.TrimSpace(l), restoringPrefix); ok {
			if _, u, ok := strings.Cut(rest, " "); ok {
				out[u] = true
			}
		} else if u, ok := strings.CutPrefix(strings.TrimSpace(l), restoredPrefix); ok {
			delete(out, u)
		}
	}
	return out
}

// trashPath resolves a manifest path inside dir and refuses one that leaves it.
func trashPath(dir, rel string) (string, error) {
	if !filepath.IsLocal(rel) {
		return "", fmt.Errorf("manifest path %q is outside the trash folder", rel)
	}
	return filepath.Join(dir, rel), nil
}

// checkManifest refuses a manifest from a newer fss or one naming files
// outside the trash folder.
func checkManifest(dir string, m trashManifest) error {
	if m.Version > trashManifestVersion {
		return fmt.Errorf("this trash was written by a newer fss (manifest version %d, this build reads up to %d); upgrade fss", m.Version, trashManifestVersion)
	}
	var rels []string
	if m.Database != "" {
		rels = append(rels, m.Database)
	}
	for _, e := range m.Studios {
		rels = append(rels, e.Files...)
		rels = append(rels, e.Exports...)
	}
	for _, rel := range rels {
		if _, err := trashPath(dir, rel); err != nil {
			return err
		}
	}
	return nil
}

// copyIntoTrash copies src into dir/sub with its mtime and returns the path
// relative to dir.
func copyIntoTrash(dir, sub, src string) (string, error) {
	data, err := os.ReadFile(src)
	if err != nil {
		return "", err
	}
	var mt time.Time
	if fi, err := os.Stat(src); err == nil {
		mt = fi.ModTime()
	}
	rel := filepath.Join(sub, filepath.Base(src))
	return rel, writeDurable(filepath.Join(dir, rel), data, mt)
}

func hashFiles(h io.Writer, paths []string) error {
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if errors.Is(err, fs.ErrNotExist) {
			_, _ = fmt.Fprintf(h, "%s absent\n", p)
			continue
		}
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		_, _ = fmt.Fprintf(h, "%s %x\n", p, sum)
	}
	return nil
}

func (s *forgetSession) storeFiles(key store.StudioKey) ([]string, error) {
	if s.flat == nil {
		return nil, nil
	}
	files, err := s.flat.StudioFiles(key)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(files))
	for i, f := range files {
		out[i] = f.Path
	}
	sort.Strings(out)
	return out, nil
}

// trashPrints are the fingerprints of what a studio's trash was written from:
// the store's data (with run history) and the --files exports. They are
// compared apart because a database copy covers only the first.
type trashPrints struct{ data, exports string }

// dataPrint changes whenever anything forget would remove from the store for
// key changes, run history included.
func (s *forgetSession) dataPrint(key store.StudioKey) (string, error) {
	h := sha256.New()
	if s.db != nil {
		f, err := s.db.Fingerprint(key)
		if err != nil {
			return "", err
		}
		_, _ = io.WriteString(h, f+"\n")
	}
	files, err := s.storeFiles(key)
	if err != nil {
		return "", err
	}
	if err := hashFiles(h, files); err != nil {
		return "", err
	}
	if s.flat != nil {
		runs, err := s.studioRuns(key)
		if err != nil {
			return "", err
		}
		for _, r := range runs {
			_, _ = fmt.Fprintf(h, "run %d\n", r.StartedAt.UnixNano())
		}
	}
	ack, err := s.studioAck(key)
	if err != nil {
		return "", err
	}
	writeAckPrint(h, ack)
	mark, err := s.studioMark(key)
	if err != nil {
		return "", err
	}
	writeMarkPrint(h, mark)
	return hex.EncodeToString(h.Sum(nil)), nil
}

// studioMark is when the studio was marked in flight, nil when it is not.
func (s *forgetSession) studioMark(key store.StudioKey) (*time.Time, error) {
	marks, err := s.st.InFlightStudios()
	if err != nil {
		return nil, err
	}
	return findMark(marks, key), nil
}

func findMark(marks []store.InFlightMark, key store.StudioKey) *time.Time {
	for _, m := range marks {
		if m.StudioURL == key.String() {
			since := m.Since
			return &since
		}
	}
	return nil
}

func writeMarkPrint(h io.Writer, m *time.Time) {
	if m != nil {
		_, _ = fmt.Fprintf(h, "in-flight %s\n", m.UTC().Format(time.RFC3339Nano))
	}
}

// studioAck is the studio's doctor acknowledgement, nil when it has none.
func (s *forgetSession) studioAck(key store.StudioKey) (*store.RunAck, error) {
	acks, err := s.st.RunAcks()
	if err != nil {
		return nil, err
	}
	return findAck(acks, key), nil
}

func findAck(acks []store.RunAck, key store.StudioKey) *store.RunAck {
	for i := range acks {
		if acks[i].StudioURL == key.String() {
			return &acks[i]
		}
	}
	return nil
}

func writeAckPrint(h io.Writer, a *store.RunAck) {
	if a == nil {
		return
	}
	b, _ := json.Marshal(a)
	_, _ = fmt.Fprintf(h, "ack %s\n", b)
}

func (s *forgetSession) exportPrint(key store.StudioKey) (string, error) {
	exports, err := s.exportFiles(key)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	if err := hashFiles(h, exports); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// studioRuns reads key's run history now, under the studio lock when the
// caller holds it. The flat log is re-read only when its size or mtime moved.
func (s *forgetSession) studioRuns(key store.StudioKey) ([]store.RunRecord, error) {
	if s.db != nil {
		return s.db.StudioRuns(key)
	}
	if err := s.refreshFlatRuns(); err != nil {
		return nil, err
	}
	return s.runsOf(key), nil
}

func (s *forgetSession) refreshFlatRuns() error {
	var sig runLogSig
	if fi, err := os.Stat(filepath.Join(s.ref.Path, store.RunLogName)); err == nil {
		sig = runLogSig{size: fi.Size(), mod: fi.ModTime(), exists: true}
	}
	if s.runsSigSet && sig == s.runsSig {
		return nil
	}
	runs, err := s.flat.Runs()
	if err != nil {
		return err
	}
	s.runs, s.runsSig, s.runsSigSet = runs, sig, true
	return nil
}

func (s *forgetSession) runsOf(key store.StudioKey) []store.RunRecord {
	var out []store.RunRecord
	for _, r := range s.runs {
		if r.StudioURL == key.String() {
			out = append(out, r)
		}
	}
	return out
}

// trashExports copies the --files exports of key into the trash.
func (s *forgetSession) trashExports(dir string, key store.StudioKey) ([]string, error) {
	exports, err := s.exportFiles(key)
	if err != nil {
		return nil, err
	}
	var rels []string
	for _, f := range exports {
		rel, err := copyIntoTrash(dir, trashFilesDir, f)
		if err != nil {
			return nil, err
		}
		rels = append(rels, rel)
	}
	return rels, nil
}

// writeTrash puts everything forget will remove for key into dir. The caller
// holds the studio lock, so the prints match what was written.
func (s *forgetSession) writeTrash(dir string, key store.StudioKey) (trashStudio, trashPrints, error) {
	var p trashPrints
	runs, err := s.studioRuns(key)
	if err != nil {
		return trashStudio{}, p, err
	}
	e := trashStudio{URL: key.String(), Runs: runs}
	if e.Ack, err = s.studioAck(key); err != nil {
		return e, p, err
	}
	if e.InFlight, err = s.studioMark(key); err != nil {
		return e, p, err
	}
	if s.db != nil {
		fp, err := s.db.Footprint(key)
		if err != nil {
			return e, p, err
		}
		e.Studio, e.Scenes, e.SoftDeleted, e.PriceSnapshots = fp.Studio, fp.Scenes, fp.SoftDeleted, fp.PriceSnapshots
		scenes, err := s.db.Load(key)
		if err != nil {
			return e, p, err
		}
		if key == store.TorrentKey {
			if e.Torrents, err = s.db.Torrents(); err != nil {
				return e, p, err
			}
			e.TorrentCount = len(e.Torrents)
		}
		rel := filepath.Join(trashStudiosDir, output.Slugify(key.String())+".json")
		sf := models.StudioFile{
			SchemaVersion: models.StoreSchemaVersion,
			StudioURL:     key.String(),
			ScrapedAt:     trashScrapedAt(fp.Studio),
			SceneCount:    len(scenes),
			Scenes:        scenes,
		}
		if sf.Scenes == nil {
			sf.Scenes = []models.Scene{}
		}
		if err := os.MkdirAll(filepath.Join(dir, trashStudiosDir), 0o700); err != nil {
			return e, p, err
		}
		if err := output.WriteJSON(sf, filepath.Join(dir, rel)); err != nil {
			return e, p, err
		}
		e.Files = []string{rel}
	} else {
		fp, err := s.flat.Footprint(s.runs, key)
		if err != nil {
			return e, p, err
		}
		e.Scenes, e.SoftDeleted, e.PriceSnapshots = fp.Scenes, fp.SoftDeleted, fp.PriceSnapshots
		files, err := s.storeFiles(key)
		if err != nil {
			return e, p, err
		}
		for _, f := range files {
			rel, err := copyIntoTrash(dir, trashStudiosDir, f)
			if err != nil {
				return e, p, err
			}
			e.Files = append(e.Files, rel)
		}
	}
	if e.Exports, err = s.trashExports(dir, key); err != nil {
		return e, p, err
	}
	if p.data, err = s.dataPrint(key); err != nil {
		return e, p, err
	}
	p.exports, err = s.exportPrint(key)
	return e, p, err
}

// errStudioGone: the studio was no longer in the store when its turn came.
var errStudioGone = errors.New("no longer in the store")

// errStudioChanged: the studio is not what the planned dry run saw.
var errStudioChanged = errors.New(forgetChangedReason)

// apply forgets the present studios in two phases. Phase 1 writes the whole
// trash and its manifest; any failure there removes the trash and deletes
// nothing. Phase 2 deletes one studio at a time under its lock, after checking
// that it has not changed since phase 1 (and re-trashing it if it has), so
// each studio is either fully present or removed with its trash.
func (s *forgetSession) apply(ctx context.Context, res *forgetResult, present []int) error {
	dir, err := makeTrashDir(forgetTrashRoot(), forgetNow())
	if err != nil {
		return err
	}
	res.Trash = dir
	// The copy is read only in phase 1; it is closed before anything removes
	// the folder, since Windows cannot delete an open file.
	var backup *store.SQLite
	closeBackup := func() {
		if backup != nil {
			_ = backup.Close()
			backup = nil
		}
	}
	fail := func(err error) error {
		closeBackup()
		_ = os.RemoveAll(dir)
		res.Trash = ""
		if res.Database != nil {
			res.Database.Copy = ""
		}
		for _, i := range present {
			res.Studios[i].Status = forgetNotRemoved
		}
		if ctx.Err() != nil {
			return interruptedForget(fmt.Errorf("interrupted while writing the trash; nothing was removed: %w", err))
		}
		return fmt.Errorf("writing the trash failed; nothing was removed: %w", err)
	}
	man := trashManifest{Version: trashManifestVersion, CreatedAt: forgetNow().UTC(), Store: s.ref, All: s.o.all}
	fromBackup := s.o.all && s.db != nil
	var backupAcks []store.RunAck
	var backupMarks []store.InFlightMark
	if fromBackup {
		copyPath := filepath.Join(dir, trashDatabaseName)
		if err := s.db.BackupTo(ctx, copyPath); err != nil {
			return fail(err)
		}
		if backup, err = store.OpenSQLiteImmutable(copyPath); err != nil {
			return fail(err)
		}
		man.Database = trashDatabaseName
		res.Database.Copy = copyPath
		if backupAcks, err = backup.RunAcks(); err != nil {
			return fail(err)
		}
		if backupMarks, err = backup.InFlightStudios(); err != nil {
			return fail(err)
		}
	}

	entries := make([]trashStudio, len(present))
	prints := make([]trashPrints, len(present))
	for n, i := range present {
		if err := ctx.Err(); err != nil {
			return fail(err)
		}
		key := store.KeyFor(res.Studios[i].URL)
		if backup != nil {
			if err := s.trashFromBackup(ctx, dir, backup, backupAcks, backupMarks, key, &entries[n], &prints[n]); err != nil {
				return fail(err)
			}
			continue
		}
		unlock, err := s.lockStudio(ctx, key)
		if err != nil {
			return fail(err)
		}
		entries[n], prints[n], err = s.writeTrash(dir, key)
		unlock()
		if err != nil {
			return fail(err)
		}
	}
	closeBackup()
	man.Studios = entries
	if err := writeManifest(dir, man); err != nil {
		return fail(err)
	}
	store.SyncDir(filepath.Dir(dir))

	removed := make([]bool, len(present))
	var firstErr error
	gone := 0
	for n, i := range present {
		if forgetTestHook != nil {
			forgetTestHook(n)
		}
		st := &res.Studios[i]
		if firstErr == nil && ctx.Err() != nil {
			firstErr = interruptedForget(fmt.Errorf("interrupted; the studios not yet removed were kept: %w", ctx.Err()))
		}
		if firstErr != nil {
			st.Status = forgetNotRemoved
			continue
		}
		refreshed, touched, err := s.forgetOne(ctx, dir, &man, n, prints[n], fromBackup)
		if errors.Is(err, errStudioGone) {
			*st = forgetStudio{Input: st.Input, URL: st.URL, Status: forgetNotFound}
			gone++
			continue
		}
		if errors.Is(err, errStudioChanged) {
			*st = forgetStudio{URL: st.URL, Name: st.Name, Status: forgetChanged, Error: forgetChangedReason}
			continue
		}
		if refreshed {
			st.Scenes, st.SoftDeleted, st.PriceSnapshots = man.Studios[n].Scenes, man.Studios[n].SoftDeleted, man.Studios[n].PriceSnapshots
			st.Runs, st.Torrents = len(man.Studios[n].Runs), man.Studios[n].TorrentCount
		}
		if err != nil {
			st.Status = forgetNotRemoved
			if touched {
				st.Status = forgetPartlyRemoved
			}
			st.Error = err.Error()
			if ctx.Err() != nil {
				firstErr = interruptedForget(fmt.Errorf("interrupted; the studios not yet removed were kept: %w", err))
			} else {
				firstErr = fmt.Errorf("forgetting %s: %w", st.URL, err)
			}
			if !touched {
				continue
			}
		}
		// A partly removed studio keeps its trash like a removed one.
		removed[n] = true
		if err == nil {
			st.Status = forgetRemoved
		}
		for _, rel := range append(append([]string(nil), man.Studios[n].Files...), man.Studios[n].Exports...) {
			st.TrashFiles = append(st.TrashFiles, filepath.Join(dir, rel))
		}
		if fromBackup && len(man.Studios[n].Files) == 0 {
			st.TrashFiles = append([]string{filepath.Join(dir, trashDatabaseName)}, st.TrashFiles...)
		}
	}

	if s.db != nil && anyTrue(removed) {
		pruned, err := s.db.PruneVocabulary()
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("pruning unused names: %w", err)
		}
		res.Pruned = nonZero(pruned)
	}
	if err := s.finishTrash(dir, man, removed); err != nil && firstErr == nil {
		firstErr = err
	}
	if !anyTrue(removed) {
		res.Trash = ""
		if res.Database != nil {
			res.Database.Copy = ""
		}
		if gone > 0 && firstErr == nil && s.o.planned == nil {
			firstErr = withCode(codeInvalidArgs, fmt.Errorf("none of the studios named is in the library at %s; nothing to forget", s.ref.Path))
		}
	}
	if firstErr == nil && fromBackup && anyTrue(removed) {
		s.reclaim(ctx, res)
	}
	return firstErr
}

// trashFromBackup describes key from the database copy, and copies its
// exports (which the copy does not hold) under the studio lock.
func (s *forgetSession) trashFromBackup(ctx context.Context, dir string, backup *store.SQLite, acks []store.RunAck, marks []store.InFlightMark, key store.StudioKey, e *trashStudio, p *trashPrints) error {
	fp, err := backup.Footprint(key)
	if err != nil {
		return err
	}
	*e = trashStudio{URL: key.String(), Studio: fp.Studio, Scenes: fp.Scenes, SoftDeleted: fp.SoftDeleted, PriceSnapshots: fp.PriceSnapshots,
		RunCount: fp.Runs, TorrentCount: fp.Torrents, Ack: findAck(acks, key), InFlight: findMark(marks, key)}
	dbPrint, err := backup.Fingerprint(key)
	if err != nil {
		return err
	}
	// The form dataPrint gives a database studio with no files.
	h := sha256.New()
	_, _ = io.WriteString(h, dbPrint+"\n")
	writeAckPrint(h, e.Ack)
	writeMarkPrint(h, e.InFlight)
	p.data = hex.EncodeToString(h.Sum(nil))
	if !s.o.files {
		return nil
	}
	unlock, err := s.lockStudio(ctx, key)
	if err != nil {
		return err
	}
	defer unlock()
	if e.Exports, err = s.trashExports(dir, key); err != nil {
		return err
	}
	p.exports, err = s.exportPrint(key)
	return err
}

// reclaim shrinks the database file after --all. It runs once the copy exists
// and the deletes are done, so a failure here costs only the saved space.
func (s *forgetSession) reclaim(ctx context.Context, res *forgetResult) {
	if res.Database == nil {
		return
	}
	if err := forgetVacuum(ctx, s.db); err != nil {
		res.Database.ReclaimError = err.Error()
		return
	}
	after := databaseInfo(s.ref.Path).Bytes
	if after > res.Database.Bytes {
		res.Database.ReclaimError = fmt.Sprintf("the database file is not smaller than before (%s, was %s)", humanBytes(uint64(after)), humanBytes(uint64(res.Database.Bytes)))
		return
	}
	res.Database.Reclaimed = true
	res.Database.BytesAfter = after
}

// forgetOne deletes one studio under its lock. When it changed since phase 1,
// its trash is rewritten first and the manifest with it. refreshed reports
// that; touched reports that deleting began, so its trash must be kept even
// if the rest failed.
func (s *forgetSession) forgetOne(ctx context.Context, dir string, man *trashManifest, n int, want trashPrints, fromBackup bool) (refreshed, touched bool, err error) {
	key := store.KeyFor(man.Studios[n].URL)
	unlock, err := s.lockStudio(ctx, key)
	if err != nil {
		return false, false, err
	}
	defer unlock()
	if gone, err := s.gone(key); err != nil {
		return false, false, err
	} else if gone {
		return false, false, errStudioGone
	}
	nowData, err := s.dataPrint(key)
	if err != nil {
		return false, false, err
	}
	if s.o.planned.differs(key, nowData) {
		return false, false, errStudioChanged
	}
	nowExports, err := s.exportPrint(key)
	if err != nil {
		return false, false, err
	}
	rewrite := false
	switch {
	case nowData != want.data:
		entry, _, err := s.writeTrash(dir, key)
		if err != nil {
			return false, false, fmt.Errorf("it changed since the trash was written, and rewriting its trash failed: %w", err)
		}
		// The database copy predates the change, so restore must not use it.
		entry.Retrashed = fromBackup
		man.Studios[n] = entry
		refreshed = true
	case nowExports != want.exports:
		exports, err := s.trashExports(dir, key)
		if err != nil {
			return false, false, fmt.Errorf("its exports changed since the trash was written, and copying them again failed: %w", err)
		}
		man.Studios[n].Exports = exports
		rewrite = true
	}
	if refreshed || rewrite {
		if err := writeManifest(dir, *man); err != nil {
			return false, false, err
		}
	}
	// Written before the delete: restore only brings back studios that are
	// absent, so a mark on one that was never deleted is harmless, and a kill
	// after the delete never leaves a removed studio unmarked.
	if err := markRemoving(dir, key.String()); err != nil {
		return refreshed, false, err
	}
	// Listed before Forget: flat CSVs are found through the JSON files it removes.
	exports, err := s.exportFiles(key)
	if err != nil {
		return refreshed, false, err
	}
	// The SQLite delete is one transaction, so a failed one touched nothing;
	// the flat one removes file by file.
	touched = s.flat != nil
	if s.db != nil {
		err = s.db.ForgetRecorded(key, store.ForgottenRecord{At: forgetNow(), Trash: filepath.Base(dir), Files: s.leftoverFiles(key)})
	} else {
		err = s.st.Forget(key)
	}
	if err != nil {
		return refreshed, touched, err
	}
	touched = true
	if err := markRemoved(dir, key.String()); err != nil {
		return refreshed, true, err
	}
	for _, p := range exports {
		if err := forgetRemove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return refreshed, true, err
		}
	}
	return refreshed, true, nil
}

// leftoverFiles are the studio's JSON files in out_dir that a database forget
// leaves behind, by name and content hash, so doctor notes those files and no
// other. With --files they are removed, so there are none. out_dir is listed
// once per run; a file that appears later is not recorded, and doctor then
// reports it as missing from the database.
func (s *forgetSession) leftoverFiles(key store.StudioKey) []store.ForgottenFile {
	if s.o.files {
		return nil
	}
	if s.outNames == nil {
		_, _, names, err := scanFlat(s.outDir)
		if err != nil {
			names = map[string][]string{}
		}
		s.outNames = names
	}
	var out []store.ForgottenFile
	for _, name := range s.outNames[key.String()] {
		if sum, err := fileSHA256(filepath.Join(s.outDir, name)); err == nil {
			out = append(out, store.ForgottenFile{Name: name, SHA256: sum})
		}
	}
	return out
}

func fileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// gone reports that nothing is stored for key any more: another forget got
// there first.
func (s *forgetSession) gone(key store.StudioKey) (bool, error) {
	if s.flat != nil {
		files, err := s.flat.StudioFiles(key)
		if err != nil {
			return false, err
		}
		for _, f := range files {
			if _, err := os.Lstat(f.Path); errors.Is(err, fs.ErrNotExist) {
				if _, err := s.flat.Index(); err != nil {
					return false, err
				}
				break
			}
		}
		if err := s.refreshFlatRuns(); err != nil {
			return false, err
		}
	}
	_, ok, err := s.footprint(key)
	return !ok && err == nil, err
}

// finishTrash drops the trash of studios that were not removed, so the folder
// holds exactly what is gone. With none removed the folder goes entirely.
func (s *forgetSession) finishTrash(dir string, man trashManifest, removed []bool) error {
	if !anyTrue(removed) {
		return os.RemoveAll(dir)
	}
	kept := man.Studios[:0:0]
	for n, e := range man.Studios {
		if removed[n] {
			e.Removed = true
			kept = append(kept, e)
			continue
		}
		for _, rel := range append(append([]string(nil), e.Files...), e.Exports...) {
			_ = os.Remove(filepath.Join(dir, rel))
		}
	}
	man.Studios = kept
	if err := writeManifest(dir, man); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(dir, trashRemovedName))
	return nil
}

func anyTrue(b []bool) bool {
	for _, v := range b {
		if v {
			return true
		}
	}
	return false
}

func nonZero(m map[string]int) map[string]int {
	out := map[string]int{}
	for k, v := range m {
		if v > 0 {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// currentStoreRef is the store forget and restore would use, without opening it.
func currentStoreRef(c *config.Config, o forgetOpts) (forgetStoreRef, error) {
	if dbPath := dbPathFor(c, o.db); dbPath != "" {
		abs, err := filepath.Abs(dbPath)
		return forgetStoreRef{Kind: "sqlite", Path: abs}, err
	}
	dir := o.outDir
	if dir == "" && c != nil {
		dir = c.OutDir
	}
	if dir == "" {
		dir = "."
	}
	abs, err := filepath.Abs(dir)
	return forgetStoreRef{Kind: "flat", Path: abs}, err
}

func sameStore(a, b forgetStoreRef) bool {
	if a.Kind != b.Kind {
		return false
	}
	if ai, err := os.Stat(a.Path); err == nil {
		if bi, err := os.Stat(b.Path); err == nil {
			return os.SameFile(ai, bi)
		}
	}
	return filepath.Clean(a.Path) == filepath.Clean(b.Path)
}

// listTrash reads every trash folder in root, newest first.
func listTrash(root string) []forgetTrashEntry {
	out := []forgetTrashEntry{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, e := range entries {
		t, ok := parseTrashName(e.Name())
		if !e.IsDir() || !ok {
			continue
		}
		dir := filepath.Join(root, e.Name())
		te := forgetTrashEntry{Name: e.Name(), Path: dir, CreatedAt: t}
		if m, err := readManifest(dir); err == nil {
			te.Complete = true
			te.CreatedAt, te.Store, te.All, te.Studios, te.Reason = m.CreatedAt, m.Store, m.All, len(m.Studios), m.Reason
			for _, s := range m.Studios {
				te.Scenes += s.Scenes
				te.Torrents += s.TorrentCount
			}
		}
		out = append(out, te)
	}
	sort.SliceStable(out, func(i, j int) bool { return trashOrder(out[i].Name) > trashOrder(out[j].Name) })
	return out
}

// trashOrder sorts folder names by time, then by same-second suffix.
func trashOrder(name string) string {
	t, _ := parseTrashName(name)
	n := 1
	if i := strings.LastIndexByte(name, '-'); i > 0 {
		if v, err := strconv.Atoi(name[i+1:]); err == nil {
			n = v
		}
	}
	return fmt.Sprintf("%s %06d", t.UTC().Format(trashLayout), n)
}
