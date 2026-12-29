package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

var importCmd = &cobra.Command{
	Use:   "import <file-or-dir> [file-or-dir ...]",
	Short: "Load studio JSON files, or the metadata of torrents, into the SQLite database",
	Long: `Load one or more studio JSON files (or every *.json in a directory) into the
SQLite store.

The database schema is a superset of the JSON layout, so nothing is lost. Each
file's own "studioUrl" decides which studio it belongs to — filenames are not
parsed.

Existing database scenes are merged with the file by default: a scene present in
both takes the file's values, price history is carried forward, and scenes only
in the database are kept. Pass --replace to make the file authoritative instead,
which deletes database scenes absent from it.

With --torrents, the metadata in .torrent files is kept in the database too, so
that the files are no longer needed. fss identify --db uses it for the videos it
fits, and fss stash import and fss cove import do with --db --db-torrents.
Tracker addresses, page links and infohashes are not stored.`,
	Args: func(cmd *cobra.Command, args []string) error {
		if cmd.Flags().Changed("torrents") {
			return nil
		}
		return cobra.MinimumNArgs(1)(cmd, args)
	},
	RunE: runImport,
}

func init() {
	rootCmd.AddCommand(importCmd)
	importCmd.Flags().String("db", "", "path to SQLite database (no value = the configured db, or the default location)")
	importCmd.Flags().Lookup("db").NoOptDefVal = "default"
	importCmd.Flags().Bool("replace", false, "make each file authoritative: delete stored scenes it does not contain")
	importCmd.Flags().StringArray("torrents", nil,
		"also keep the metadata in .torrent files: a folder, searched recursively, or one file (repeatable; no tracker is contacted)")
	importCmd.Flags().Bool("dry-run", false, "report what would be imported without writing")
}

func runImport(cmd *cobra.Command, args []string) error {
	dbPath := resolveDBPath(cmd)
	if dbPath == "" {
		return fmt.Errorf("--db is required (pass --db for the default location, or --db /path/to/file.db)")
	}
	replace, _ := cmd.Flags().GetBool("replace")
	dryRun, _ := cmd.Flags().GetBool("dry-run")

	withTorrents := cmd.Flags().Changed("torrents")
	if withTorrents && replace {
		return errors.New("--replace cannot be combined with --torrents, which only adds to the stored torrent data")
	}

	var files []string
	if len(args) > 0 || !withTorrents {
		var err error
		if files, err = collectJSONFiles(args); err != nil {
			return err
		}
		if len(files) == 0 {
			return fmt.Errorf("no .json files found in %s", strings.Join(args, ", "))
		}
		files = dropNonStudioFiles(args, files, os.Stderr)
		if len(files) == 0 {
			return fmt.Errorf("no studio files found in %s", strings.Join(args, ", "))
		}
	}
	if withTorrents {
		paths, _ := torrentsFrom(cmd)
		ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
		err := importTorrents(ctx, dbPath, paths, dryRun, os.Stdout)
		stop()
		if err != nil || len(files) == 0 {
			return err
		}
	}

	// A dry run must not create anything. Opening a database that does not
	// exist yet would create the file (and its directory), which made
	// --dry-run fail outright on a first import — the case it is most useful
	// for. With no database there is simply nothing stored to merge against.
	var db *store.SQLite
	if _, statErr := os.Stat(dbPath); !dryRun || statErr == nil {
		if !dryRun {
			if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
				return fmt.Errorf("creating database directory: %w", err)
			}
		}
		opened, err := store.NewSQLite(dbPath)
		if err != nil {
			return fmt.Errorf("opening database: %w", err)
		}
		defer func() { _ = opened.Close() }()
		db = opened
	} else {
		fmt.Printf("No database at %s yet — it would be created.\n", dbPath)
	}

	// Two files describing the same studio is common (a re-scrape saved
	// alongside the original) and silently destructive: the merge is
	// last-write-wins per field, so whichever lands second decides. Name both
	// rather than let the outcome depend on filenames.
	seenStudios := map[store.StudioKey]string{}

	var imported, skipped int
	for _, path := range files {
		n, studioURL, err := importFile(db, path, replace, dryRun)
		if err != nil {
			fmt.Fprintf(os.Stderr, "warning: %s: %v\n", path, err)
			skipped++
			continue
		}
		key := store.KeyFor(studioURL)
		if prev, dup := seenStudios[key]; dup {
			fmt.Fprintf(os.Stderr,
				"warning: %s and %s both contain %s — the later file wins field by field; "+
					"files are processed oldest-first by modification time\n",
				filepath.Base(prev), filepath.Base(path), studioURL)
		}
		seenStudios[key] = path
		imported += n
	}

	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	fmt.Printf("Done: %s %d scene(s) from %d file(s)", verb, imported, len(files)-skipped)
	if skipped > 0 {
		fmt.Printf(", %d file(s) skipped", skipped)
	}
	fmt.Println()
	if skipped > 0 {
		return &exitError{code: ExitFailure, err: fmt.Errorf("%d file(s) could not be imported", skipped), reported: true}
	}
	return nil
}

// collectJSONFiles expands each argument: a directory contributes its *.json
// entries (not recursive), a file contributes itself.
//
// The result is ordered oldest-first by modification time. Merging is
// last-write-wins per field, so processing order decides which version of a
// re-scraped studio survives — and sorting by name made that depend on the
// filenames. A browser saving a second download as `studio (1).json` sorts it
// *before* `studio.json`, so the newer file would be overwritten by the older
// one. Modification time is the only ordering here that reflects data recency.
//
// Ties break on path so the order is deterministic.
func collectJSONFiles(args []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, arg := range args {
		info, err := os.Stat(arg)
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", arg, err)
		}
		if !info.IsDir() {
			if !seen[arg] {
				seen[arg] = true
				out = append(out, arg)
			}
			continue
		}
		matches, err := filepath.Glob(filepath.Join(arg, "*.json"))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			if !seen[m] {
				seen[m] = true
				out = append(out, m)
			}
		}
	}
	mtimes := make(map[string]time.Time, len(out))
	for _, p := range out {
		if info, err := os.Stat(p); err == nil {
			mtimes[p] = info.ModTime()
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := mtimes[out[i]], mtimes[out[j]]
		if a.Equal(b) {
			return out[i] < out[j]
		}
		return a.Before(b)
	})
	return out, nil
}

// dropNonStudioFiles removes files found by expanding a directory argument that
// are not studio files (the stash import changelog, run records), noting each
// on w. A file named on the command line is kept so a wrong one still errors.
// Only JSON that is not an object, or an object without a studioUrl key, is
// skipped; anything else, including unreadable or malformed files, is kept so
// the import reports the real error.
func dropNonStudioFiles(args, files []string, w io.Writer) []string {
	explicit := map[string]bool{}
	for _, a := range args {
		if info, err := os.Stat(a); err == nil && !info.IsDir() {
			explicit[a] = true
		}
	}
	var out []string
	for _, p := range files {
		if explicit[p] || !notStudioFile(p) {
			out = append(out, p)
			continue
		}
		_, _ = fmt.Fprintf(w, "note: skipping %s: not a studio file (no studioUrl)\n", p)
	}
	return out
}

// notStudioFile reports whether path is valid JSON that cannot be a studio file.
func notStudioFile(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil || !json.Valid(data) {
		return false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(data, &obj); err != nil {
		return true // valid JSON, not an object
	}
	_, has := obj["studioUrl"]
	return !has
}

// importFile loads one studio file into db and returns how many scenes the
// studio ends up with and which studio URL it belongs to.
//
// db may be nil on a dry run when the database does not exist yet; the file is
// then reported as-is, since there is nothing stored to merge against.
func importFile(db *store.SQLite, path string, replace, dryRun bool) (int, string, error) {
	sf, err := readStudioFile(path)
	if err != nil {
		return 0, "", err
	}
	if store.KeyFor(sf.StudioURL) == store.TorrentKey {
		return 0, "", store.ErrTorrentKey
	}
	if len(sf.Scenes) == 0 {
		return 0, "", nil
	}
	var st store.Store
	if db != nil {
		st = db
	}
	n, err := importStudioFile(context.Background(), st, sf, path, replace, dryRun, os.Stdout)
	return n, sf.StudioURL, err
}

// readStudioFile reads and validates one studio JSON file.
func readStudioFile(path string) (models.StudioFile, error) {
	var sf models.StudioFile
	data, err := os.ReadFile(path)
	if err != nil {
		return sf, err
	}
	if err := json.Unmarshal(data, &sf); err != nil {
		return sf, fmt.Errorf("parsing: %w", err)
	}
	if sf.SchemaVersion > models.StoreSchemaVersion {
		return sf, fmt.Errorf("store schema v%d is newer than this build's v%d — upgrade fss",
			sf.SchemaVersion, models.StoreSchemaVersion)
	}
	// The studio URL comes from the file, never the filename: Slugify is lossy
	// and its hash suffix is not reversible.
	if sf.StudioURL == "" {
		return sf, fmt.Errorf("no studioUrl in file — cannot tell which studio these scenes belong to")
	}
	return sf, nil
}

// importStudioFile merges one studio file into db (either store); fss forget
// --restore goes through it too. It returns how many scenes the studio ends
// up with and prints one line per studio to w.
func importStudioFile(ctx context.Context, db store.Store, sf models.StudioFile, path string, replace, dryRun bool, w io.Writer) (int, error) {
	if len(sf.Scenes) == 0 {
		return 0, nil
	}
	// db is nil only on a dry run against a database that does not exist yet:
	// there is nothing to lock and nothing stored to merge against.
	if db != nil {
		unlock, err := db.LockContext(ctx, store.KeyFor(sf.StudioURL))
		if err != nil {
			return 0, fmt.Errorf("locking studio: %w", err)
		}
		defer func() { _ = unlock.Close() }()
	}
	return importLocked(db, sf, path, replace, dryRun, w)
}

// importDest is what an import writes through: a store, or a restore's
// transaction.
type importDest interface {
	Load(key store.StudioKey) ([]models.Scene, error)
	Save(key store.StudioKey, scenes []models.Scene) error
	UpsertStudio(key store.StudioKey, studio models.Studio) error
}

// importLocked is importStudioFile for a caller that already holds the
// studio's lock, which is not re-entrant.
func importLocked(db importDest, sf models.StudioFile, path string, replace, dryRun bool, w io.Writer) (int, error) {
	if len(sf.Scenes) == 0 {
		return 0, nil
	}
	key := store.KeyFor(sf.StudioURL)

	var existing []models.Scene
	if db != nil {
		var err error
		existing, err = db.Load(key)
		if err != nil {
			return 0, fmt.Errorf("loading stored scenes: %w", err)
		}
	}
	existingByKey := make(map[sceneKey]models.Scene, len(existing))
	for _, s := range existing {
		existingByKey[keyOf(s)] = s
	}

	incoming := make([]models.Scene, 0, len(sf.Scenes))
	seen := make(map[sceneKey]bool, len(sf.Scenes))
	for _, s := range sf.Scenes {
		s.StudioURL = sf.StudioURL
		k := keyOf(s)
		if seen[k] {
			continue
		}
		seen[k] = true
		if prev, ok := existingByKey[k]; ok {
			s = importCarryOver(s, prev)
		}
		incoming = append(incoming, s)
	}
	if !replace {
		for _, s := range existing {
			if !seen[keyOf(s)] {
				incoming = append(incoming, s)
			}
		}
	}

	scraper.Debugf(1, "import: %s → %s (%d in file, %d stored, %d after merge)",
		path, sf.StudioURL, len(sf.Scenes), len(existing), len(incoming))

	if dryRun {
		_, _ = fmt.Fprintf(w, "  %-50s  →  %s (%d scene(s))\n", truncate(filepath.Base(path), 50), sf.StudioURL, len(incoming))
		return len(incoming), nil
	}

	if err := db.Save(key, incoming); err != nil {
		return 0, fmt.Errorf("saving: %w", err)
	}
	if err := db.UpsertStudio(key, studioFromFile(sf, incoming)); err != nil {
		fmt.Fprintf(os.Stderr, "warning: %s: could not update studio record: %v\n", path, err)
	}
	_, _ = fmt.Fprintf(w, "  %-50s  →  %s (%d scene(s))\n", truncate(filepath.Base(path), 50), sf.StudioURL, len(incoming))
	return len(incoming), nil
}

// studioFromFile derives the studios-table row the JSON does not carry: site ID
// and display name come from the scenes, AddedAt from the earliest first-seen
// timestamp available.
func studioFromFile(sf models.StudioFile, scenes []models.Scene) models.Studio {
	st := models.Studio{URL: sf.StudioURL}
	for _, s := range scenes {
		if st.SiteID == "" {
			st.SiteID = s.SiteID
		}
		if st.Name == "" {
			st.Name = s.Studio
		}
		if t := s.FirstSeenAt; !t.IsZero() && (st.AddedAt.IsZero() || t.Before(st.AddedAt)) {
			st.AddedAt = t
		}
	}
	if st.AddedAt.IsZero() {
		st.AddedAt = sf.ScrapedAt
	}
	if st.AddedAt.IsZero() {
		st.AddedAt = time.Now().UTC()
	}
	if !sf.ScrapedAt.IsZero() {
		last := sf.ScrapedAt
		st.LastScrapedAt = &last
	}
	return st
}

// importCarryOver is carryOver for a file's scene against its stored twin. The
// file holds a whole history that usually overlaps the stored one, so the two
// are merged as sets rather than replayed one after the other, which would
// duplicate every snapshot on each re-import.
func importCarryOver(fresh, existing models.Scene) models.Scene {
	// A file's detailMissing must not mark a stored scene that is complete.
	if fresh.DetailMissing && !existing.DetailMissing {
		fresh.DetailMissing = false
	}
	fresh = preserveEnrichment(fresh, existing)
	return mergePriceHistories(fresh, existing)
}

func mergePriceHistories(fresh, existing models.Scene) models.Scene {
	type key struct {
		date time.Time
		snap models.PriceSnapshot
	}
	keyOf := func(p models.PriceSnapshot) key {
		d := p.Date.UTC().Truncate(time.Second)
		p.Date = time.Time{}
		return key{d, p}
	}
	seen := map[key]bool{}
	var all []models.PriceSnapshot
	for _, list := range [][]models.PriceSnapshot{existing.PriceHistory, fresh.PriceHistory} {
		for _, p := range list {
			if k := keyOf(p); !seen[k] {
				seen[k] = true
				all = append(all, p)
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Date.Before(all[j].Date) })

	// Legacy scenes carry a lowest price without the snapshots that produced
	// it; the replay below would otherwise zero it.
	var lowest float64
	var lowestDate *time.Time
	haveLowest := false
	for _, sc := range []models.Scene{fresh, existing} {
		if (sc.LowestPrice > 0 || sc.LowestPriceDate != nil) && (!haveLowest || sc.LowestPrice < lowest) {
			lowest, lowestDate, haveLowest = sc.LowestPrice, sc.LowestPriceDate, true
		}
	}

	fresh.PriceHistory = nil
	fresh.LowestPrice = 0
	fresh.LowestPriceDate = nil
	for _, p := range all {
		fresh.AddPrice(p)
	}
	if haveLowest && (fresh.LowestPrice == 0 && fresh.LowestPriceDate == nil || lowest < fresh.LowestPrice) {
		fresh.LowestPrice, fresh.LowestPriceDate = lowest, lowestDate
	}
	return fresh
}
