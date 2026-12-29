package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/internal/torrentmeta"
	"github.com/Anastylosis/FSS/internal/torrentscene"
	"github.com/Anastylosis/FSS/models"
)

// Torrent data in the database: `fss import --torrents` writes it, and identify
// and the server imports read it.

// noScenesError says that a source holds no scene to use. Data from torrents
// beside it may still be enough.
type noScenesError struct{ msg string }

func (e *noScenesError) Error() string { return e.msg }

// loadWithSaved is loadScenesTo that also returns the torrent data in the
// database, nil when o names no database or it holds none. With such data, a
// database without scenes is no error, unless a filter asks for scenes.
func loadWithSaved(c *config.Config, o sourceOpts, w io.Writer) ([]models.Scene, sceneSource, *torrentscene.Saved, error) {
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
	if saved == nil {
		return scenes, src, nil, err
	}
	_, _ = fmt.Fprintf(w, "Loaded the torrent data of %d video file(s)\n", saved.Len())
	return scenes, src, saved, nil
}

func loadSaved(path string) (*torrentscene.Saved, error) {
	if dbMissing(path) {
		return nil, nil
	}
	db, err := openDBForRead(path)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	defer func() { _ = db.Close() }()
	kept, err := readRecords(db)
	if err != nil || len(kept) == 0 {
		return nil, err
	}
	records := make([]torrentscene.Record, 0, len(kept))
	for _, k := range kept {
		records = append(records, k.Record)
	}
	return torrentscene.NewSaved(records), nil
}

// keptRecord is a stored record with the scene row it came from.
type keptRecord struct {
	torrentscene.Record
	scene models.Scene
}

// readRecords returns the stored records by scene ID. A file whose scene is
// gone, which only an older fss can cause, is left out.
func readRecords(db *store.SQLite) (map[string]keptRecord, error) {
	files, scenes, err := db.Torrents()
	if err != nil {
		return nil, err
	}
	byID := make(map[string]models.Scene, len(scenes))
	for _, sc := range scenes {
		if sc.SiteID == store.TorrentSiteID && sc.DeletedAt == nil {
			byID[sc.ID] = sc
		}
	}
	out := make(map[string]keptRecord, len(files))
	for _, f := range files {
		sc, ok := byID[f.SceneID()]
		if f.Status == string(torrentscene.StatusMatched) && !ok {
			continue
		}
		out[f.SceneID()] = keptRecord{Record: recordOf(f, sc), scene: sc}
	}
	return out, nil
}

func recordOf(f store.TorrentFile, sc models.Scene) torrentscene.Record {
	rec := torrentscene.Record{
		Name: f.Name, Size: f.Size, Status: torrentscene.Status(f.Status),
		Pack: f.Pack, NameOnly: f.NameOnly, Shared: f.Shared, Sources: f.Sources,
	}
	if rec.Status == torrentscene.StatusMatched {
		rec.Fields = torrentmeta.Fields{
			Title: sc.Title, Studio: sc.Studio, Description: sc.Description, CoverURL: sc.Thumbnail, Date: sc.Date,
			DurationSec: sc.Duration, DurationExact: f.DurationExact, StudioFromSite: f.SiteStudio,
			Performers: sc.Performers, Tags: sc.Tags,
		}
	}
	rec.Fields.Possible, rec.Fields.Ambiguous = f.Possible, f.Ambiguous
	return rec
}

func fileOf(rec torrentscene.Record) store.TorrentFile {
	return store.TorrentFile{
		Name: rec.Name, Size: rec.Size, Status: string(rec.Status),
		TorrentDetails: store.TorrentDetails{
			Pack: rec.Pack, NameOnly: rec.NameOnly, Shared: rec.Shared, Sources: rec.Sources,
			SiteStudio: rec.Fields.StudioFromSite, DurationExact: rec.Fields.DurationExact,
			Possible: rec.Fields.Possible, Ambiguous: rec.Fields.Ambiguous,
		},
	}
}

func sceneOf(rec torrentscene.Record, at time.Time) models.Scene {
	f := rec.Fields
	return models.Scene{
		ID: fileOf(rec).SceneID(), SiteID: store.TorrentSiteID, StudioURL: store.TorrentKey.String(),
		Title: f.Title, Studio: f.Studio, Description: f.Description, Thumbnail: f.CoverURL, Date: f.Date,
		Duration: f.DurationSec, Performers: f.Performers, Tags: f.Tags, ScrapedAt: at,
	}
}

// torrentImportCounts is what an import into the database did.
type torrentImportCounts struct {
	added, changed, unchanged int
	stored, described         int      // in the database afterwards
	nowAmbiguous              []string // files whose data this import ended
}

// importTorrents keeps the data of the torrents in paths in the database. A dry
// run only reads, and creates no database.
func importTorrents(ctx context.Context, dbPath string, paths []string, dryRun bool, w io.Writer) error {
	set, _, _, err := loadTorrentSet(ctx, w, paths, nil, sourceOpts{})
	if err != nil {
		return interruptedOr(ctx, err)
	}
	fresh, err := torrentscene.Records(ctx, set)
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
	n, err := mergeTorrents(db, fresh, dryRun)
	if err != nil {
		return err
	}
	printTorrentImport(w, n, dryRun)
	return nil
}

// mergeTorrents merges records into those stored. The caller holds the lock,
// except on a dry run, where db may be nil.
func mergeTorrents(db *store.SQLite, fresh []torrentscene.Record, dryRun bool) (torrentImportCounts, error) {
	var n torrentImportCounts
	kept := map[string]keptRecord{}
	if db != nil {
		var err error
		if kept, err = readRecords(db); err != nil {
			return n, fmt.Errorf("loading the stored torrent data: %w", err)
		}
	}
	now := time.Now().UTC()
	for _, rec := range fresh {
		id := fileOf(rec).SceneID()
		old, ok := kept[id]
		if ok {
			rec = old.Update(rec)
		}
		switch {
		case !ok:
			n.added++
		case rec.Equal(old.Record):
			n.unchanged++
			continue
		default:
			n.changed++
			if old.Status == torrentscene.StatusMatched && rec.Status == torrentscene.StatusAmbiguous {
				n.nowAmbiguous = append(n.nowAmbiguous, rec.Name)
			}
		}
		kept[id] = keptRecord{Record: rec, scene: sceneOf(rec, now)}
	}

	files, scenes := make([]store.TorrentFile, 0, len(kept)), []models.Scene{}
	for _, k := range kept {
		files = append(files, fileOf(k.Record))
		if k.Status == torrentscene.StatusMatched {
			scenes = append(scenes, k.scene)
		}
	}
	n.stored, n.described = len(files), len(scenes)
	if dryRun || n.added+n.changed == 0 {
		return n, nil
	}
	if err := db.SaveTorrents(files, scenes); err != nil {
		return n, fmt.Errorf("saving the torrent data: %w", err)
	}
	return n, nil
}

func printTorrentImport(w io.Writer, n torrentImportCounts, dryRun bool) {
	verb, holds := "imported", "The database holds"
	if dryRun {
		verb, holds = "would import", "The database would hold"
	}
	_, _ = fmt.Fprintf(w, "Torrents: %s %d video file(s): %d new, %d changed, %d already stored\n",
		verb, n.added+n.changed+n.unchanged, n.added, n.changed, n.unchanged)
	_, _ = fmt.Fprintf(w, "%s torrent data of %d video file(s): %d described, %d with too little text or several descriptions\n",
		holds, n.stored, n.described, n.stored-n.described)
	if k := len(n.nowAmbiguous); k > 0 {
		shown := n.nowAmbiguous[:min(k, maxNamesShown)]
		_, _ = fmt.Fprintf(w, "No longer used, because another torrent describes them differently: %d: %s\n", k, strings.Join(shown, ", "))
	}
}
