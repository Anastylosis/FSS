package cmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
)

func restoreCore(ctx context.Context, c *config.Config, o forgetOpts) (forgetResult, error) {
	root := forgetTrashRoot()
	res := forgetResult{Mode: "restore", Applied: o.apply, Studios: []forgetStudio{}, Swept: []string{},
		Restore: &forgetRestoreRe{Root: root, Available: listTrash(root), Studios: []restoredStudio{}}}
	if len(o.urls) > 0 || len(o.creators) > 0 || o.all || o.files {
		return res, withCode(codeInvalidArgs, errors.New("--restore takes only an optional trash folder name, not studio URLs, --creator, --all or --files"))
	}
	ref, err := currentStoreRef(c, o)
	if err != nil {
		return res, err
	}
	res.Store = ref

	var chosen *forgetTrashEntry
	for i, e := range res.Restore.Available {
		// The newest forget, not a copy that a full scrape made since.
		if (o.restoreName == "" && e.Complete && e.Reason == "") || e.Name == o.restoreName {
			chosen = &res.Restore.Available[i]
			break
		}
	}
	switch {
	case chosen == nil && o.restoreName != "":
		return res, withCode(codeInvalidArgs, fmt.Errorf("no trash folder %q in %s", o.restoreName, root))
	case chosen == nil && o.apply:
		return res, withCode(codeInvalidArgs, fmt.Errorf("nothing to restore: no trash in %s", root))
	case chosen == nil:
		return res, nil
	case !chosen.Complete:
		return res, withCode(codeInvalidArgs, fmt.Errorf("trash folder %s is incomplete: it was being written when fss stopped, and nothing was removed for it", chosen.Name))
	}
	man, err := readManifest(chosen.Path)
	if err != nil {
		return res, err
	}
	if err := checkManifest(chosen.Path, man); err != nil {
		return res, withCode(codeInvalidArgs, fmt.Errorf("trash folder %s: %w", chosen.Name, err))
	}
	if !sameStore(man.Store, ref) {
		return res, refuseForget(refusalOtherStore, fmt.Sprintf("trash %s came from the %s store at %s, not the %s store at %s; %s",
			chosen.Name, man.Store.Kind, man.Store.Path, ref.Kind, ref.Path, storeHint(man.Store)))
	}
	res.Restore.Chosen = chosen.Name
	if o.restoreOnly != nil {
		if man.Studios, err = pickTrashed(man.Studios, o.restoreOnly); err != nil {
			return res, withCode(codeInvalidArgs, fmt.Errorf("trash folder %s: %w", chosen.Name, err))
		}
	}
	rs, err := openRestorer(chosen.Path, man, o.apply)
	if err != nil {
		return res, err
	}
	defer rs.close()
	for _, e := range man.Studios {
		r := restoredStudio{URL: e.URL, Status: forgetWouldRestore, Scenes: e.Scenes, Runs: e.runCount(), Torrents: e.TorrentCount}
		if e.Studio != nil {
			r.Name = e.Studio.Name
		}
		if reason, err := rs.skipReason(e); err != nil {
			return res, err
		} else if reason != "" {
			r.Status, r.Reason, r.Scenes, r.Runs, r.Torrents = forgetSkipped, reason, 0, 0, 0
		}
		res.Restore.Studios = append(res.Restore.Studios, r)
	}
	if !o.apply {
		return res, nil
	}
	return res, rs.apply(ctx, res.Restore.Studios)
}

// pickTrashed returns the studios that urls names, in the order of the trash.
func pickTrashed(all []trashStudio, urls []string) ([]trashStudio, error) {
	want := map[string]bool{}
	for _, u := range urls {
		want[store.KeyFor(normalizeInputURL(u)).String()] = true
	}
	var out []trashStudio
	for _, e := range all {
		if want[e.URL] {
			out = append(out, e)
			delete(want, e.URL)
		}
	}
	if len(want) > 0 || len(out) == 0 {
		return nil, fmt.Errorf("it does not hold %s", strings.Join(slices.Sorted(maps.Keys(want)), ", "))
	}
	return out, nil
}

func storeHint(ref forgetStoreRef) string {
	if ref.Kind == "sqlite" {
		return fmt.Sprintf("restore it with --db=%s", ref.Path)
	}
	return fmt.Sprintf("restore it with --db= --out-dir %s", ref.Path)
}

// restorer brings studios of one trash folder back into the store they came
// from. It restores only studios that are absent from the store: merging into
// one that was scraped since would roll it back.
type restorer struct {
	dir     string
	man     trashManifest
	removed map[string]removeState
	// restoring (flat only): studios whose earlier restore began and never
	// finished.
	restoring map[string]bool
	st        store.Store // nil on a dry run against a database that does not exist
	db        *store.SQLite
	flat      *store.Flat
	backup    *store.SQLite
	// backupRuns are the database copy's runs by studio, loaded on apply.
	backupRuns map[string][]store.RunRecord
	closers    []func()
}

func openRestorer(dir string, man trashManifest, apply bool) (*restorer, error) {
	rs := &restorer{dir: dir, man: man, removed: readRemoving(dir), restoring: map[string]bool{}, backupRuns: map[string][]store.RunRecord{}}
	if man.Store.Kind == "sqlite" {
		if _, err := os.Stat(man.Store.Path); err == nil || apply {
			if apply {
				if err := os.MkdirAll(filepath.Dir(man.Store.Path), 0o700); err != nil {
					return nil, err
				}
			}
			db, err := openForgetDB(man.Store.Path, apply)
			if err != nil {
				return nil, err
			}
			rs.db, rs.st = db, db
			rs.closers = append(rs.closers, func() { _ = db.Close() })
		}
	} else {
		rs.restoring = readRestoring(dir)
		rs.flat = store.NewFlat(man.Store.Path, nil)
		rs.st = rs.flat
		if _, err := rs.flat.Index(); err != nil {
			return nil, err
		}
	}
	if apply && man.Database != "" {
		p, err := trashPath(dir, man.Database)
		if err != nil {
			return nil, err
		}
		backup, closeBackup, err := openDBCopyForRead(p)
		if err != nil {
			rs.close()
			return nil, fmt.Errorf("opening the database copy: %w", err)
		}
		rs.backup = backup
		rs.closers = append(rs.closers, closeBackup)
		runs, err := backup.Runs()
		if err != nil {
			rs.close()
			return nil, err
		}
		for _, r := range runs {
			rs.backupRuns[r.StudioURL] = append(rs.backupRuns[r.StudioURL], r)
		}
	}
	return rs, nil
}

func (rs *restorer) close() {
	for _, c := range rs.closers {
		c()
	}
}

// flatFiles are the trashed files of an entry with the paths they go back to:
// the original names in the store's directory, the canonical file first.
func (rs *restorer) flatFiles(e trashStudio) (rels, dsts []string) {
	canonical := store.Slugify(e.URL) + ".json"
	for pass := 0; pass < 2; pass++ {
		for _, rel := range e.Files {
			if (filepath.Base(rel) == canonical) == (pass == 0) {
				rels = append(rels, rel)
				dsts = append(dsts, filepath.Join(rs.man.Store.Path, filepath.Base(rel)))
			}
		}
	}
	return rels, dsts
}

// present reports whether the store holds the studio itself: a studios row or
// scenes (SQLite), or any file under its names (flat). Runs alone do not count;
// they are merged.
func (rs *restorer) present(e trashStudio) (bool, error) {
	key := store.KeyFor(e.URL)
	if rs.db != nil {
		fp, err := rs.db.Footprint(key)
		return fp.Studio != nil || fp.Scenes > 0 || fp.Torrents > 0, err
	}
	if rs.flat == nil {
		return false, nil
	}
	_, dsts := rs.flatFiles(e)
	for _, p := range dsts {
		if empty, err := emptyFile(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		} else if err == nil && !empty {
			return true, nil
		}
	}
	files, err := rs.flat.StudioFiles(key)
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if empty, err := emptyFile(f.Path); err != nil || !empty {
			return true, nil
		}
	}
	return false, nil
}

// emptyFile reports whether p is a zero-length regular file: it carries no
// data, so a crashed write there does not make a studio present.
func emptyFile(p string) (bool, error) {
	fi, err := os.Lstat(p)
	if err != nil {
		return false, err
	}
	return fi.Mode().IsRegular() && fi.Size() == 0, nil
}

// provenRemoved reports, for a studio whose delete began and is not marked
// done, that this trash's forget did delete it and nothing stored it since:
// the database's forgotten record names this trash folder. UpsertStudio clears
// the record and a later forget replaces it. The flat store has no such
// record.
func (rs *restorer) provenRemoved(rec store.ForgottenRecord, ok bool) bool {
	return ok && rec.Trash == filepath.Base(rs.dir)
}

func (rs *restorer) skipReason(e trashStudio) (string, error) {
	present, err := rs.present(e)
	if err != nil {
		return "", err
	}
	if !e.Removed {
		switch rs.removed[e.URL] {
		case removeUnmarked:
			return "not removed: the forget stopped before it reached this studio", nil
		case removeStarted:
			proven := false
			if rs.db != nil && !present {
				m, err := rs.db.Forgotten()
				if err != nil {
					return "", err
				}
				rec, ok := m[store.KeyFor(e.URL).String()]
				proven = rs.provenRemoved(rec, ok)
			}
			if !proven {
				return notSureReason + rs.mergeHint(e), nil
			}
		}
	}
	if !present {
		return "", nil
	}
	if rs.restoring[e.URL] && rs.flat != nil {
		if left, err := rs.leftover(e); err != nil || left {
			return "", err
		}
	}
	return rs.presentReason() + rs.mergeHint(e), nil
}

func (rs *restorer) presentReason() string {
	if rs.man.Reason == trashFullScrape {
		return "a copy made before a full scrape dropped scenes, and the studio is still in the store; restore only brings back studios that are absent. "
	}
	return presentReason
}

const (
	notSureReason = "not sure it was removed: the forget stopped while deleting it, and it may have been scraped or forgotten again since. "
	presentReason = "already in the store; restore only brings back studios that are absent. "
)

// leftover reports (flat) that the files the store holds for e are what an
// earlier restore wrote before it stopped: each one is byte for byte its
// trashed copy (or empty, which counts as absent), and no other file names
// the studio. Redoing the restore then writes nothing over them, so a stale
// restoring.log line is harmless.
func (rs *restorer) leftover(e trashStudio) (bool, error) {
	key := store.KeyFor(e.URL)
	rels, dsts := rs.flatFiles(e)
	ours := map[string]bool{}
	for i, dst := range dsts {
		ours[dst] = true
		if missing, err := isMissing(dst); err != nil || missing {
			if err != nil {
				return false, err
			}
			continue
		}
		// A killed no-hard-link write leaves an empty placeholder.
		if empty, err := emptyFile(dst); err != nil {
			return false, err
		} else if empty {
			continue
		}
		if same, err := sameAsTrash(rs.dir, rels[i], dst); err != nil || !same {
			return false, err
		}
	}
	files, err := rs.flat.StudioFiles(key)
	if err != nil {
		return false, err
	}
	for _, f := range files {
		if !ours[f.Path] {
			return false, nil
		}
	}
	return true, nil
}

func isMissing(p string) (bool, error) {
	_, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	return false, err
}

// sameAsTrash reports whether dst holds exactly the trashed file rel.
func sameAsTrash(dir, rel, dst string) (bool, error) {
	have, err := os.ReadFile(dst)
	if err != nil {
		return false, err
	}
	src, err := trashPath(dir, rel)
	if err != nil {
		return false, err
	}
	want, err := os.ReadFile(src)
	if err != nil {
		return false, fmt.Errorf("reading the trash: %w", err)
	}
	return bytes.Equal(have, want), nil
}

func (rs *restorer) mergeHint(e trashStudio) string {
	switch {
	case store.KeyFor(e.URL) == store.TorrentKey:
		return "To use the trashed torrent data instead, forget what is stored now first."
	case rs.man.Store.Kind != "sqlite":
		return fmt.Sprintf("Its trashed files are in %s; copy them over by hand.", filepath.Join(rs.dir, trashStudiosDir))
	case len(e.Files) > 0:
		return fmt.Sprintf("To merge the trashed copy, run: fss import --db=%s %s", rs.man.Store.Path, filepath.Join(rs.dir, e.Files[0]))
	}
	return fmt.Sprintf("To merge the trashed copy, run: fss export --db=%s --out-dir %s %s && fss import --db=%s %s",
		filepath.Join(rs.dir, rs.man.Database), restoreMergeDir, e.URL, rs.man.Store.Path, restoreMergeDir)
}

// restoreMergeDir is the folder the merge hint for an --all trash exports into.
const restoreMergeDir = "fss-merge"

func (rs *restorer) apply(ctx context.Context, out []restoredStudio) error {
	var firstErr error
	for n, e := range rs.man.Studios {
		r := &out[n]
		if err := ctx.Err(); err != nil {
			r.Status, r.Error, r.Scenes, r.Runs, r.Torrents = forgetFailed, "interrupted", 0, 0, 0
			if firstErr == nil {
				firstErr = interruptedForget(err)
			}
			continue
		}
		res, err := rs.restoreOne(ctx, e)
		switch {
		case err != nil:
			r.Status, r.Error, r.Scenes, r.Runs, r.Torrents = forgetFailed, err.Error(), 0, 0, 0
			if firstErr == nil {
				firstErr = fmt.Errorf("restoring %s: %w", e.URL, err)
			}
		case res.skip != "":
			r.Status, r.Reason, r.Scenes, r.Runs, r.Torrents = forgetSkipped, res.skip, 0, 0, 0
		default:
			r.Status, r.Scenes, r.Runs, r.Torrents, r.Reason, r.Warning = forgetRestored, res.scenes, res.runs, res.torrents, "", res.warning
		}
	}
	return firstErr
}

type restoreOutcome struct {
	scenes, runs int
	torrents     int
	skip         string
	warning      string
}

func restoreHook(point, url string) {
	if restoreTestHook != nil {
		restoreTestHook(point, url)
	}
}

// restoreOne restores one studio under its lock, held across the presence
// check and every write because the SQLite lock is not re-entrant.
func (rs *restorer) restoreOne(ctx context.Context, e trashStudio) (restoreOutcome, error) {
	key := store.KeyFor(e.URL)
	unlock, err := rs.st.LockContext(ctx, key)
	if err != nil {
		return restoreOutcome{}, err
	}
	defer func() { _ = unlock.Close() }()
	if rs.flat != nil {
		// The index was read before the lock; a file written since must count.
		if _, err := rs.flat.Refresh(); err != nil {
			return restoreOutcome{}, err
		}
	}
	if skip, err := rs.skipReason(e); err != nil || skip != "" {
		return restoreOutcome{skip: skip}, err
	}
	if rs.db != nil {
		return rs.restoreRows(key, e)
	}
	return rs.restoreFiles(key, e)
}

// trashedRuns are the run records the trash holds for e.
func (rs *restorer) trashedRuns(e trashStudio) []store.RunRecord {
	if rs.backup != nil && !e.Retrashed {
		return rs.backupRuns[e.URL]
	}
	return e.Runs
}

// errNotProven: inside the restore's transaction, the forgotten record no
// longer shows that this trash's forget deleted the studio.
var errNotProven = errors.New("not proven removed")

// restoreRows restores a studio into the database in one transaction: the
// studios row, its scenes the way fss import writes them, the runs merge, the
// acknowledgement and the clearing of the forgotten record. The studio's
// absence is checked inside the same transaction, so a kill or an error at any
// point leaves the database as it was. The studios row goes in before the
// import, so added_at comes back as it was, and again after it, so the stored
// name wins over the one import derives.
func (rs *restorer) restoreRows(key store.StudioKey, e trashStudio) (restoreOutcome, error) {
	var out restoreOutcome
	files, paths, err := rs.trashedScenes(key, e)
	if err != nil {
		return out, err
	}
	torrents := e.Torrents
	if key == store.TorrentKey && rs.backup != nil && !e.Retrashed {
		if torrents, err = rs.backup.Torrents(); err != nil {
			return out, err
		}
	}
	trashed := rs.trashedRuns(e)
	err = rs.db.Restore(key, func(tx *store.RestoreTx) error {
		if !e.Removed && rs.removed[e.URL] == removeStarted {
			rec, ok, err := tx.Forgotten()
			if err != nil {
				return err
			}
			if !rs.provenRemoved(rec, ok) {
				return errNotProven
			}
		}
		if e.Studio != nil && key != store.TorrentKey {
			if err := tx.UpsertStudio(key, *e.Studio); err != nil {
				return err
			}
		}
		restoreHook("studio", e.URL)
		if key == store.TorrentKey {
			var scenes []models.Scene
			for _, sf := range files {
				scenes = append(scenes, sf.Scenes...)
			}
			out.scenes, out.torrents = len(scenes), len(torrents)
			if err := tx.Save(key, scenes); err != nil {
				return err
			}
			if err := tx.SaveTorrents(torrents); err != nil {
				return err
			}
			return tx.ClearForgotten()
		}
		for i, sf := range files {
			n, err := importLocked(tx, sf, paths[i], false, false, io.Discard)
			if err != nil {
				return err
			}
			if n > 0 {
				out.scenes = n
			}
			if i == 0 {
				restoreHook("import", e.URL)
			}
		}
		if e.Studio != nil {
			if err := tx.UpsertStudio(key, *e.Studio); err != nil {
				return err
			}
		}
		var err error
		if out.runs, err = tx.MergeRuns(trashed); err != nil {
			return err
		}
		restoreHook("runs", e.URL)
		if e.Ack != nil {
			if err := tx.RestoreAck(*e.Ack); err != nil {
				return err
			}
		}
		if e.InFlight != nil {
			if err := tx.MarkInFlight(*e.InFlight); err != nil {
				return err
			}
		}
		return tx.ClearForgotten()
	})
	switch {
	case errors.Is(err, store.ErrStudioPresent):
		return restoreOutcome{skip: rs.presentReason() + rs.mergeHint(e)}, nil
	case errors.Is(err, errNotProven):
		return restoreOutcome{skip: notSureReason + rs.mergeHint(e)}, nil
	case err != nil:
		return restoreOutcome{}, err
	}
	return out, nil
}

// trashedScenes reads everything the restore of e imports, before anything is
// written: the database copy's scenes (--all), then the trashed JSON files.
func (rs *restorer) trashedScenes(key store.StudioKey, e trashStudio) ([]models.StudioFile, []string, error) {
	var files []models.StudioFile
	var paths []string
	if rs.backup != nil && !e.Retrashed {
		scenes, err := rs.backup.Load(key)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, models.StudioFile{SchemaVersion: models.StoreSchemaVersion, StudioURL: key.String(),
			ScrapedAt: trashScrapedAt(e.Studio), Scenes: scenes})
		paths = append(paths, filepath.Join(rs.dir, rs.man.Database))
	}
	var jsonPaths []string
	for _, rel := range e.Files {
		p, err := trashPath(rs.dir, rel)
		if err != nil {
			return nil, nil, err
		}
		jsonPaths = append(jsonPaths, p)
	}
	ordered, err := collectJSONFiles(jsonPaths)
	if err != nil {
		return nil, nil, err
	}
	for _, p := range ordered {
		sf, err := readStudioFile(p)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", p, err)
		}
		files, paths = append(files, sf), append(paths, p)
	}
	return files, paths, nil
}

// restoreFiles restores a studio into the flat store: its files, then its
// runs and acknowledgement. restoring.log marks the studio first, so a restore
// killed part-way is redone by the next one; leftover decides whether a redo
// is safe. The in-flight mark is set before the files, so a kill after them
// cannot lose it. A failure removes only the files this restore created.
func (rs *restorer) restoreFiles(key store.StudioKey, e trashStudio) (restoreOutcome, error) {
	var out restoreOutcome
	if err := markRestoring(rs.dir, e.URL, forgetNow()); err != nil {
		return out, fmt.Errorf("recording the restore in the trash folder: %w", err)
	}
	// A mark made since the forget is cleared; the trashed one is put back.
	if err := rs.flat.ClearInFlight(key); err != nil {
		out.warning = fmt.Sprintf("restored, but its in-flight mark could not be cleared: %v", err)
	} else if e.InFlight != nil {
		if _, err := rs.flat.MarkInFlight(key, *e.InFlight); err != nil {
			out.warning = fmt.Sprintf("restored, but its in-flight mark could not be set again: %v", err)
		}
	}
	created, kept, err := rs.putBackFiles(e)
	if err == nil {
		restoreHook("files", e.URL)
		if out.runs, err = rs.flat.MergeRuns(key, e.Runs); err == nil {
			restoreHook("runs", e.URL)
		}
	}
	if err != nil {
		// With no file of the studio left, it is absent again: the restore
		// mark and the in-flight mark go. Files a killed restore wrote stay,
		// and so do both marks.
		if rs.undo(created) == nil && !kept {
			_ = rs.flat.ClearInFlight(key)
			_ = markRestored(rs.dir, e.URL)
		}
		if errors.Is(err, errFilePresent) {
			return restoreOutcome{skip: rs.presentReason() + rs.mergeHint(e)}, nil
		}
		return restoreOutcome{}, err
	}
	rs.restoreAck(key, e)
	out.scenes = e.Scenes
	if err := markRestored(rs.dir, e.URL); err != nil {
		out.warning = fmt.Sprintf("restored, but %s could not be updated: %v", trashRestoringName, err)
	}
	return out, nil
}

// restoreAck (flat) puts the trashed acknowledgement back unless one exists by
// now. A failure only makes doctor flag the studio again.
func (rs *restorer) restoreAck(key store.StudioKey, e trashStudio) {
	if e.Ack == nil {
		return
	}
	_, _ = rs.flat.RestoreRunAck(key, *e.Ack)
}

// undo removes the files a failed restore created, each only while it is still
// byte for byte its trashed copy. Files that were there before the restore
// began (left by a killed one, equal to the trash) stay.
func (rs *restorer) undo(created map[string]string) error {
	var firstErr error
	for dst, rel := range created {
		if missing, err := isMissing(dst); missing || err != nil {
			if err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		same, err := sameAsTrash(rs.dir, rel, dst)
		if err == nil && same {
			err = os.Remove(dst)
		}
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if err == nil && !same && firstErr == nil {
			firstErr = fmt.Errorf("%s changed during the restore", dst)
		}
	}
	store.SyncDir(rs.man.Store.Path)
	return firstErr
}

// beforeRestoreWrite is a test seam between the absence check and the write.
var beforeRestoreWrite func(dst string)

// errFilePresent: a file of the studio appeared after the absence check, so
// the studio is in the store and the restore skips it.
var errFilePresent = errors.New("a file of the studio appeared during the restore")

// putBackFiles writes the trashed files back byte for byte under their
// original names. A name that holds a file already is not written: the caller
// found the studio absent, or every such file equal to its trashed copy (a
// redo). created maps what this call wrote to its trash path; kept reports
// that a file was already there. A failure removes what it wrote.
func (rs *restorer) putBackFiles(e trashStudio) (created map[string]string, kept bool, err error) {
	rels, dsts := rs.flatFiles(e)
	created = map[string]string{}
	defer func() {
		if err != nil {
			_ = rs.undo(created)
			created = map[string]string{}
		}
	}()
	for i, rel := range rels {
		src, err := trashPath(rs.dir, rel)
		if err != nil {
			return created, kept, err
		}
		if empty, err := emptyFile(dsts[i]); err == nil && !empty {
			kept = true
			continue
		} else if err == nil {
			if err := os.Remove(dsts[i]); err != nil {
				return created, kept, err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return created, kept, err
		}
		data, err := os.ReadFile(src)
		if err != nil {
			return created, kept, err
		}
		var mt time.Time
		if fi, err := os.Stat(src); err == nil {
			mt = fi.ModTime()
		}
		if beforeRestoreWrite != nil {
			beforeRestoreWrite(dsts[i])
		}
		if err := writeDurableNew(dsts[i], data, mt); err != nil {
			if errors.Is(err, fs.ErrExist) {
				err = errFilePresent
			}
			return created, kept, err
		}
		created[dsts[i]] = rel
	}
	return created, kept, nil
}

func renderRestore(w io.Writer, res forgetResult) {
	rr := res.Restore
	if rr == nil {
		return
	}
	if len(rr.Available) == 0 {
		_, _ = fmt.Fprintf(w, "Nothing has been forgotten: no trash in %s.\n", rr.Root)
		return
	}
	_, _ = fmt.Fprintf(w, "Trash in %s:\n", rr.Root)
	for _, e := range rr.Available {
		if !e.Complete {
			_, _ = fmt.Fprintf(w, "  %s  incomplete, nothing was removed for it\n", e.Name)
			continue
		}
		what := fmt.Sprintf("%d studio(s), %d scene(s)", e.Studios, e.Scenes)
		if e.Torrents > 0 {
			what += fmt.Sprintf(", %d torrent(s)", e.Torrents)
		}
		if e.All {
			what += ", whole store"
		}
		if e.Reason == trashFullScrape {
			what += ", copied before a full scrape"
		}
		_, _ = fmt.Fprintf(w, "  %s  %s, from the %s store at %s\n", e.Name, what, e.Store.Kind, e.Store.Path)
	}
	if rr.Chosen == "" {
		return
	}
	if !res.Applied {
		_, _ = fmt.Fprintf(w, "\n--- DRY RUN (pass --apply to restore %s) ---\n", rr.Chosen)
	}
	_, _ = fmt.Fprintln(w)
	restored, skipped := 0, 0
	for _, s := range rr.Studios {
		label := s.URL
		if s.Name != "" {
			label = s.Name + "  " + s.URL
		}
		switch s.Status {
		case forgetFailed:
			_, _ = fmt.Fprintf(w, "  %s: failed: %s\n", label, s.Error)
		case forgetSkipped:
			_, _ = fmt.Fprintf(w, "  %s: skipped: %s\n", label, s.Reason)
			skipped++
		default:
			line := fmt.Sprintf("%d scene(s), %d run record(s)", s.Scenes, s.Runs)
			if s.Torrents > 0 {
				line += fmt.Sprintf(", %d torrent(s)", s.Torrents)
			}
			_, _ = fmt.Fprintf(w, "  %s  %s\n", label, line)
			if s.Warning != "" {
				_, _ = fmt.Fprintf(w, "    warning: %s\n", s.Warning)
			}
			if s.Status == forgetRestored {
				restored++
			}
		}
	}
	if res.Applied {
		_, _ = fmt.Fprintf(w, "\nRestored %d studio(s) from %s into the %s store at %s", restored, rr.Chosen, res.Store.Kind, res.Store.Path)
		if skipped > 0 {
			_, _ = fmt.Fprintf(w, ", skipped %d that are already there or were never removed", skipped)
		}
		_, _ = fmt.Fprintln(w, ". The trash folder is kept; restoring again skips whatever is back in the store by then.")
	} else {
		_, _ = fmt.Fprintf(w, "\nWould restore %d studio(s) from %s into the %s store at %s", len(rr.Studios)-skipped, rr.Chosen, res.Store.Kind, res.Store.Path)
		if skipped > 0 {
			_, _ = fmt.Fprintf(w, ", skipping %d that are already there or were never removed", skipped)
		}
		_, _ = fmt.Fprintln(w, ". Restore only brings back studios that are absent from the store.")
	}
}
