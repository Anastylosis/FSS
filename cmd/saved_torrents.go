package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/internal/torrent"
	"github.com/Anastylosis/FSS/internal/torrentscene"
	"github.com/Anastylosis/FSS/models"
)

// Torrent data in the database: `fss import --torrents` writes it, and identify
// and the server imports read it.

// noScenesError says that a source holds no scene to use. Data from torrents
// beside it may still be enough.
type noScenesError struct{ msg string }

func (e *noScenesError) Error() string { return e.msg }

// loadWithSaved is loadScenesTo that also returns the torrents stored in the
// database, none when o names no database. With such data, a database without
// scenes is no error, unless a filter asks for scenes.
func loadWithSaved(c *config.Config, o sourceOpts, w io.Writer) ([]models.Scene, sceneSource, []*torrent.Torrent, error) {
	scenes, src, err := loadScenesTo(c, o, w)
	var none *noScenesError
	filtered := len(o.studios)+len(o.performers)+len(o.creators) > 0
	if src.kind != "db" || err != nil && (filtered || !errors.As(err, &none)) {
		return scenes, src, nil, err
	}
	saved, serr := loadSaved(src.desc)
	if serr != nil {
		return nil, src, nil, codeSourceError(fmt.Errorf("loading torrent data: %w", serr))
	}
	if len(saved) == 0 {
		return scenes, src, nil, err
	}
	_, _ = fmt.Fprintf(w, "Loaded the torrent data of %d video file(s)\n", countVideos(saved))
	return scenes, src, saved, nil
}

func countVideos(torrents []*torrent.Torrent) int {
	return torrent.NewSet(torrents, torrent.ByText).Len()
}

func loadSaved(path string) ([]*torrent.Torrent, error) {
	if dbMissing(path) {
		return nil, nil
	}
	db, err := openDBForRead(path)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = db.Close() }()
	saved, _, err := readTorrents(db)
	return saved, err
}

// readTorrents returns the stored torrents, and their data by ID.
func readTorrents(db *store.SQLite) ([]*torrent.Torrent, map[string]string, error) {
	rows, err := db.Torrents()
	if err != nil {
		return nil, nil, err
	}
	var list []*torrent.Torrent
	data := make(map[string]string, len(rows))
	for _, row := range rows {
		t, err := torrentscene.Decode(row.ID, row.Data)
		if err != nil {
			return nil, nil, err
		}
		list, data[row.ID] = append(list, t), string(row.Data)
	}
	return list, data, nil
}

// torrentImportCounts is what an import into the database did.
type torrentImportCounts struct {
	added, changed, unchanged int      // torrents
	videos, described         int      // of these torrents
	nowAmbiguous              []string // files whose data this import ended
	stored                    int      // videos in the database afterwards
}

// importTorrents keeps the data of the torrents in paths in the database. A dry
// run only reads, and creates no database.
func importTorrents(ctx context.Context, dbPath string, paths []string, dryRun bool, w io.Writer) error {
	set, _, _, err := loadTorrentSet(ctx, w, paths, nil, sourceOpts{})
	if err != nil {
		return interruptedOr(ctx, err)
	}

	var db *store.SQLite
	switch {
	case !dryRun:
		if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
			return fmt.Errorf("creating database directory: %w", err)
		}
		if db, err = store.NewSQLite(dbPath); err != nil {
			return fmt.Errorf("opening database: %w", err)
		}
	case dbMissing(dbPath):
		_, _ = fmt.Fprintf(w, "No database at %s yet — it would be created.\n", dbPath)
	default:
		db, err = store.OpenSQLiteExisting(dbPath)
		if schemaIsOlder(err) {
			return fmt.Errorf("%s: %w. A dry run only reads the database; an import without --dry-run upgrades it first", dbPath, err)
		}
		if err != nil {
			return fmt.Errorf("opening database: %w", err)
		}
	}
	if db != nil {
		defer func() { _ = db.Close() }()
	}
	if !dryRun {
		unlock, err := db.LockContext(ctx, store.TorrentKey)
		if err != nil {
			return interruptedOr(ctx, fmt.Errorf("locking the torrent data: %w", err))
		}
		defer func() { _ = unlock.Close() }()
	}
	n, err := mergeTorrents(ctx, db, torrentscene.Merge(nil, set.Torrents()), dryRun)
	if err != nil {
		return interruptedOr(ctx, err)
	}
	printTorrentImport(w, n, dryRun)
	return nil
}

// mergeTorrents adds torrents to those stored. The caller holds the lock,
// except on a dry run, where db may be nil.
func mergeTorrents(ctx context.Context, db *store.SQLite, fresh []*torrent.Torrent, dryRun bool) (torrentImportCounts, error) {
	var (
		n    torrentImportCounts
		old  []*torrent.Torrent
		data map[string]string
		err  error
	)
	if db != nil {
		if old, data, err = readTorrents(db); err != nil {
			return n, fmt.Errorf("loading the stored torrent data: %w", err)
		}
	}
	isFresh := make(map[string]bool, len(fresh))
	for _, t := range fresh {
		isFresh[t.ID] = true
	}
	merged := torrentscene.Merge(old, fresh)
	rows := make([]store.Torrent, 0, len(merged))
	for _, t := range merged {
		row := store.Torrent{ID: t.ID}
		if row.Data, err = torrentscene.Encode(t); err != nil {
			return n, err
		}
		rows = append(rows, row)
		was, ok := data[t.ID]
		switch {
		case !isFresh[t.ID]:
		case !ok:
			n.added++
		case was != string(row.Data):
			n.changed++
		default:
			n.unchanged++
		}
	}

	before, after := torrentscene.NewWithStored(nil, old, nil), torrentscene.NewWithStored(nil, merged, nil)
	n.stored = countVideos(merged)
	for _, v := range torrent.NewSet(fresh, torrent.ByText).Videos() {
		video := torrentscene.Video{Name: v.Name, Size: v.Size}
		out, err := after.Resolve(ctx, video)
		if err != nil {
			return n, err
		}
		n.videos++
		if out.Status == torrentscene.StatusMatched {
			n.described++
		}
		if out.Status != torrentscene.StatusAmbiguous {
			continue
		}
		if was, err := before.Resolve(ctx, video); err != nil {
			return n, err
		} else if was.Status == torrentscene.StatusMatched && was.Method == torrent.MethodExact {
			n.nowAmbiguous = append(n.nowAmbiguous, v.Name)
		}
	}
	if dryRun || n.added+n.changed == 0 {
		return n, nil
	}
	if err := db.SaveTorrents(rows); err != nil {
		return n, fmt.Errorf("saving the torrent data: %w", err)
	}
	return n, nil
}

func printTorrentImport(w io.Writer, n torrentImportCounts, dryRun bool) {
	verb, holds := "imported", "The database holds"
	if dryRun {
		verb, holds = "would import", "The database would hold"
	}
	_, _ = fmt.Fprintf(w, "Torrents: %s %d: %d new, %d changed, %d already stored\n",
		verb, n.added+n.changed+n.unchanged, n.added, n.changed, n.unchanged)
	_, _ = fmt.Fprintf(w, "Their %d video file(s): %d described, %d with too little text or several descriptions\n",
		n.videos, n.described, n.videos-n.described)
	if k := len(n.nowAmbiguous); k > 0 {
		shown := n.nowAmbiguous[:min(k, maxNamesShown)]
		_, _ = fmt.Fprintf(w, "No longer used, because another torrent describes them differently: %d: %s\n", k, strings.Join(shown, ", "))
	}
	_, _ = fmt.Fprintf(w, "%s torrent data of %d video file(s)\n", holds, n.stored)
}
