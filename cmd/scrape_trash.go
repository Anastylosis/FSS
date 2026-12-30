package cmd

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Anastylosis/FSS/internal/store"
)

// trashFullScrape is trashManifest.Reason of a copy that keepDropped made.
const trashFullScrape = "full_scrape"

// keepDropped copies a studio to the trash when r asks for that and the save
// that follows would drop scenes. It returns the name of the trash folder, ""
// when there is nothing to keep.
func (r scrapeRun) keepDropped(st store.Store, key store.StudioKey, cov coverage, marked bool) (string, error) {
	if !r.trashDropped || !r.full || cov.incomplete || cov.dropped == 0 {
		return "", nil
	}
	name, err := r.trashStudio(st, key, marked)
	if err != nil {
		return "", withCode(codeError, fmt.Errorf(
			"this scrape would drop %d stored scenes, and copying the studio to the trash first failed, so nothing was saved: %w", cov.dropped, err))
	}
	return name, nil
}

// trashStudio copies a studio as it is stored into a new folder of the forget
// trash. The caller holds the studio lock. marked tells whether the studio was
// in flight before this scrape marked it.
func (r scrapeRun) trashStudio(st store.Store, key store.StudioKey, marked bool) (string, error) {
	s := &forgetSession{st: st}
	if db, ok := st.(*store.SQLite); ok {
		abs, err := filepath.Abs(r.dbPath)
		if err != nil {
			return "", err
		}
		s.db, s.ref = db, forgetStoreRef{Kind: "sqlite", Path: abs}
	} else {
		abs, err := filepath.Abs(r.outDir)
		if err != nil {
			return "", err
		}
		// Not st: its list of files may date from before the lock.
		s.flat = store.NewFlat(abs, nil)
		s.st, s.ref = s.flat, forgetStoreRef{Kind: "flat", Path: abs}
	}
	dir, err := makeTrashDir(forgetTrashRoot(), forgetNow())
	if err != nil {
		return "", err
	}
	entry, _, err := s.writeTrash(dir, key)
	if err == nil {
		// Restore then treats it like a forgotten studio, once it is absent.
		entry.Removed = true
		if !marked {
			entry.InFlight = nil
		}
		err = writeManifest(dir, trashManifest{Version: trashManifestVersion, CreatedAt: forgetNow().UTC(),
			Store: s.ref, Reason: trashFullScrape, Studios: []trashStudio{entry}})
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		return "", fmt.Errorf("writing %s: %w", dir, err)
	}
	store.SyncDir(filepath.Dir(dir))
	return filepath.Base(dir), nil
}
