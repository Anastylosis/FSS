package cmd

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Anastylosis/FSS/internal/config"
	"github.com/Anastylosis/FSS/internal/creators"
	"github.com/Anastylosis/FSS/internal/store"
	"github.com/Anastylosis/FSS/models"
	"github.com/Anastylosis/FSS/scraper"
)

var forgetCmd = &cobra.Command{
	Use:   "forget [studio-url ...]",
	Short: "Remove studios from the store, keeping a copy you can restore",
	Long: `Remove studios from the store fss scrapes into: the database when one is
configured (or passed with --db), otherwise the JSON files in out_dir.

Default is a dry run that lists what would be removed. Pass --apply to remove it.
Before deleting anything, --apply writes each studio out as an ordinary studio
JSON file into a trash folder in fss's data directory; fss forget --restore
brings the newest one back (or the one named), and trash older than 30 days is
swept by the next fss forget --apply. Restore brings back only studios that are
absent from the store now; one scraped since is skipped, never rolled back.

--all removes every studio. On a database it also keeps a full copy of the
database in the trash, shrinks the database file afterwards, and in text mode
asks you to type DELETE (or pass --yes).

Exported JSON/CSV files in out_dir are your outputs and are left alone unless
--files is passed; they are then moved into the trash too.`,
	RunE: runForget,
}

func init() {
	rootCmd.AddCommand(forgetCmd)
	f := forgetCmd.Flags()
	f.String("db", "", "path to SQLite database (no value = the configured db, or the default location)")
	f.Lookup("db").NoOptDefVal = "default"
	f.String("out-dir", "", "flat store directory, and where --files looks for exports (default from config)")
	f.StringArray("creator", nil, "forget every store of this creator (repeatable)")
	f.String("creators-dir", "", "directory of creator YAML files (default: config creators_dir, else ~/.config/fss/creators.d)")
	f.Bool("all", false, "forget every studio in the store")
	f.Bool("apply", false, "actually remove (default is a dry run)")
	f.Bool("files", false, "also remove the studios' exported JSON/CSV files from the output directory")
	f.Bool("yes", false, "with --all --apply: skip typing DELETE (required with --format json or without a terminal)")
	f.Bool("restore", false, "restore forgotten studios from the trash: the newest folder, or the timestamp given as argument")
	addFormatFlag(forgetCmd)
}

// forgetTrashMaxAge is how long trash is kept before forget --apply sweeps it.
const forgetTrashMaxAge = 30 * 24 * time.Hour

const (
	forgetWouldRemove = "would_remove"
	forgetRemoved     = "removed"
	forgetNotFound    = "not_found"
	forgetNotRemoved  = "not_removed"
	// forgetPartlyRemoved: the delete began and then failed (a flat file or
	// an export could not be removed); its trash is kept.
	forgetPartlyRemoved = "partly_removed"
	forgetWouldRestore  = "would_restore"
	forgetRestored      = "restored"
	forgetSkipped       = "skipped"
	forgetFailed        = "failed"
	// forgetWouldClearMark / forgetMarkCleared: the studio holds only an
	// interrupted-scrape mark, which is all there is to clear.
	forgetWouldClearMark = "would_clear_mark"
	forgetMarkCleared    = "mark_cleared"
	// forgetChanged: not what the planned dry run saw, so it was left alone.
	forgetChanged = "changed"

	refusalNotConfirmed = "not_confirmed"
	refusalNoSpace      = "insufficient_space"
	refusalOtherStore   = "other_store"
)

// Overridable in tests: the trash root and the clock that names trash folders.
var (
	forgetTrashRoot = func() string { return filepath.Join(config.DataDir(), "forgotten") }
	forgetNow       = time.Now
	// forgetTestHook runs before each studio's delete, after the trash is
	// complete.
	forgetTestHook func(n int)
	// restoreTestHook runs in a restore at each point a test kills it: after
	// the studios row, after the first imported file and after the runs merge
	// (SQLite), after the files and after the runs merge (flat).
	restoreTestHook func(point, url string)
	// forgetRemove removes an exported file.
	forgetRemove = os.Remove
	forgetFree   = freeSpace
	// forgetSyncDir makes the trash root's new directories durable.
	forgetSyncDir = store.SyncDir
	// forgetVacuum shrinks the database after --all.
	forgetVacuum = func(ctx context.Context, db *store.SQLite) error { return db.Vacuum(ctx) }
)

type forgetOpts struct {
	urls        []string
	creators    []string
	creatorsDir string
	all         bool
	apply       bool
	files       bool
	yes         bool
	restore     bool
	restoreName string
	// forApply: the dry run is the preview of an --apply run, so it opens the
	// database as that run will.
	forApply bool
	db       *string
	outDir   string
	// makePlan returns a plan with the result of a dry run. planned is one to
	// keep to, for the studios in keys: one that differs is left alone.
	makePlan bool
	planned  *forgetPlan
	keys     []store.StudioKey
	// restoreOnly names the studios of the trash folder to restore; nil is all.
	restoreOnly []string
	// argErr is a command-line mistake found while reading the flags.
	argErr error
}

type forgetStoreRef struct {
	Kind string `json:"kind"` // "sqlite" or "flat"
	Path string `json:"path"`
}

type forgetStudio struct {
	Input          string   `json:"input,omitempty"`
	URL            string   `json:"url"`
	Name           string   `json:"name,omitempty"`
	Status         string   `json:"status"`
	Scenes         int      `json:"scenes"`
	SoftDeleted    int      `json:"softDeleted"`
	PriceSnapshots int      `json:"priceSnapshots"`
	Runs           int      `json:"runs"`
	Torrents       int      `json:"torrents,omitempty"`
	Files          []string `json:"files,omitempty"`
	Exports        []string `json:"exports,omitempty"`
	TrashFiles     []string `json:"trashFiles,omitempty"`
	Error          string   `json:"error,omitempty"`
}

type forgetTotals struct {
	Studios        int `json:"studios"`
	Scenes         int `json:"scenes"`
	PriceSnapshots int `json:"priceSnapshots"`
	Runs           int `json:"runs"`
	Torrents       int `json:"torrents,omitempty"`
	Exports        int `json:"exports"`
	NotFound       int `json:"notFound"`
}

type forgetDatabase struct {
	Path      string  `json:"path"`
	Bytes     int64   `json:"bytes"`
	FreeBytes *uint64 `json:"freeBytes"`
	Copy      string  `json:"copy,omitempty"`
	// Reclaimed: after --all the database was vacuumed; BytesAfter is its size
	// then. ReclaimError says why it was not (the forget itself still stands).
	Reclaimed    bool   `json:"reclaimed,omitempty"`
	BytesAfter   int64  `json:"bytesAfter,omitempty"`
	ReclaimError string `json:"reclaimError,omitempty"`
}

type forgetResult struct {
	Mode     string           `json:"mode"` // "forget" or "restore"
	Applied  bool             `json:"applied"`
	Store    forgetStoreRef   `json:"store"`
	All      bool             `json:"all,omitempty"`
	Studios  []forgetStudio   `json:"studios"`
	Totals   forgetTotals     `json:"totals"`
	Trash    string           `json:"trash,omitempty"`
	Database *forgetDatabase  `json:"database,omitempty"`
	Swept    []string         `json:"swept"`
	Pruned   map[string]int   `json:"vocabularyPruned,omitempty"`
	Skipped  []string         `json:"skippedFiles,omitempty"`
	Restore  *forgetRestoreRe `json:"restore,omitempty"`

	// confirming marks the preview shown before the DELETE prompt.
	confirming bool
	withFiles  bool
	madePlan   *forgetPlan // with makePlan
}

// forgetPlan is what a dry run saw of each studio, as dataPrint gives it. It
// exists only as a value.
type forgetPlan struct {
	prints map[store.StudioKey]string
}

const forgetChangedReason = "changed since the preview was made"

type forgetRestoreRe struct {
	Root      string             `json:"root"`
	Available []forgetTrashEntry `json:"available"`
	Chosen    string             `json:"chosen,omitempty"`
	Studios   []restoredStudio   `json:"studios"`
}

type forgetTrashEntry struct {
	Name      string         `json:"name"`
	Path      string         `json:"path"`
	CreatedAt time.Time      `json:"createdAt"`
	Store     forgetStoreRef `json:"store"`
	All       bool           `json:"all"`
	Studios   int            `json:"studios"`
	Scenes    int            `json:"scenes"`
	Torrents  int            `json:"torrents,omitempty"`
	Complete  bool           `json:"complete"`
	// Reason is "full_scrape" for a copy that a full scrape made before it
	// dropped scenes, and absent for a forget.
	Reason string `json:"reason,omitempty"`
}

type restoredStudio struct {
	URL    string `json:"url"`
	Name   string `json:"name,omitempty"`
	Status string `json:"status"`
	Scenes int    `json:"scenes"`
	Runs   int    `json:"runs"`
	// Torrents is how many stored torrents come back; only the torrent data has any.
	Torrents int `json:"torrents,omitempty"`
	// Reason says why a studio was skipped.
	Reason string `json:"reason,omitempty"`
	Error  string `json:"error,omitempty"`
	// Warning: the studio is restored, but something after it failed.
	Warning string `json:"warning,omitempty"`
}

func forgetOptsFrom(cmd *cobra.Command, args []string) forgetOpts {
	f := cmd.Flags()
	var o forgetOpts
	o.creators, _ = f.GetStringArray("creator")
	o.creatorsDir = resolveCreatorsDir(cmd)
	o.all, _ = f.GetBool("all")
	o.apply, _ = f.GetBool("apply")
	o.files, _ = f.GetBool("files")
	o.yes, _ = f.GetBool("yes")
	o.restore, _ = f.GetBool("restore")
	if o.restore {
		if len(args) > 0 {
			o.restoreName = args[0]
		}
		o.urls = args[min(len(args), 1):]
	} else {
		o.urls = args
	}
	o.db = sourceOptsFrom(cmd).db
	o.outDir, _ = f.GetString("out-dir")
	o.argErr = bareDBArgError(cmd, args)
	return o
}

// bareDBArgError catches `--db /path`: --db takes its value only as --db=/path,
// so pflag leaves the path as a positional argument and the forget would run
// against the default database.
func bareDBArgError(cmd *cobra.Command, args []string) error {
	fl := cmd.Flags().Lookup("db")
	if fl == nil || !fl.Changed || fl.Value.String() != fl.NoOptDefVal {
		return nil
	}
	restore, _ := cmd.Flags().GetBool("restore")
	for i, a := range args {
		// A --restore folder name is neither a URL nor a path.
		if looksLikeDBPath(a) || ((!restore || i != 0) && !couldBeStudioURL(a)) {
			return withCode(codeInvalidArgs, fmt.Errorf("%q is not a studio URL and may be a database path, but --db only takes its value as --db=PATH (a space makes it a studio argument and the default database would be used); write --db=%s", a, a))
		}
	}
	return nil
}

// couldBeStudioURL is false for what cannot be a URL even once its scheme is
// supplied: no "://" and a first segment without a dot, so no host.
func couldBeStudioURL(a string) bool {
	if strings.Contains(a, "://") {
		return true
	}
	host, _, _ := strings.Cut(a, "/")
	return strings.Contains(host, ".")
}

func looksLikeDBPath(a string) bool {
	if strings.Contains(a, "://") {
		return false
	}
	switch strings.ToLower(filepath.Ext(a)) {
	case ".db", ".sqlite", ".sqlite3", ".db3":
		return true
	}
	if strings.HasPrefix(a, "/") || strings.HasPrefix(a, "./") || strings.HasPrefix(a, "../") || strings.HasPrefix(a, "~") || filepath.IsAbs(a) {
		return true
	}
	fi, err := os.Stat(a)
	return err == nil && fi.Mode().IsRegular()
}

func runForget(cmd *cobra.Command, args []string) error {
	o := forgetOptsFrom(cmd, args)
	machine := jsonMode(cmd)
	ctx, stop := signal.NotifyContext(cmdContext(cmd), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// The prompt lives here, not in the core: a core never reads stdin.
	if o.all && o.apply && !o.yes && !o.restore && !machine {
		preview := o
		preview.apply, preview.forApply = false, true
		res, err := forgetCore(ctx, cfg, preview)
		res.confirming = true
		renderForget(os.Stdout, res)
		if err != nil {
			return codedForget(err)
		}
		if !stdinIsTerminal() {
			return refuseForget(refusalNotConfirmed, "--all --apply needs you to type DELETE, and stdin is not a terminal (pass --yes to confirm unattended)")
		}
		_, _ = fmt.Fprint(cmd.ErrOrStderr(), "\nThis forgets every studio in the store. Type DELETE to continue: ")
		// Read aside so Ctrl-C ends the wait; the signal context swallows it.
		answered := make(chan string, 1)
		go func() {
			line, _ := bufio.NewReader(promptIn).ReadString('\n')
			answered <- line
		}()
		var line string
		select {
		case line = <-answered:
		case <-ctx.Done():
			_, _ = fmt.Fprintln(cmd.ErrOrStderr())
			return interruptedForget(errors.New("interrupted at the prompt; nothing was removed"))
		}
		if strings.TrimSpace(line) != "DELETE" {
			return refuseForget(refusalNotConfirmed, "not confirmed; nothing was removed")
		}
		o.yes = true
	}

	res, err := forgetCore(ctx, cfg, o)
	err = codedForget(err)
	if machine {
		return emitJSON(cmd, res, err)
	}
	renderForget(os.Stdout, res)
	return err
}

// codedForget pins codeError on an uncoded error: toJSONError would otherwise
// guess from the message, and a filesystem error is not a transport failure.
func codedForget(err error) error {
	var ce *codedError
	if err == nil || errors.As(err, &ce) {
		return err
	}
	return withCode(codeError, err)
}

func refuseForget(reason, msg string) error {
	return &exitError{code: ExitRefused, err: withReason(codeRefused, reason, errors.New(msg))}
}

func interruptedForget(err error) error {
	return &exitError{code: ExitInterrupted, err: withCode(codeInterrupted, err)}
}

// forgetTarget is one studio to forget: the key, and what the operator typed.
type forgetTarget struct {
	input string
	key   store.StudioKey
}

// forgetSession holds the open store and what each target holds in it.
type forgetSession struct {
	o      forgetOpts
	ref    forgetStoreRef
	db     *store.SQLite
	flat   *store.Flat
	st     store.Store
	idx    store.FlatIndex
	runs   []store.RunRecord
	outDir string
	// runsSig is the flat run log's state when runs was last read.
	runsSig    runLogSig
	runsSigSet bool
	exports    *store.Flat
	// lockExports is false when out_dir is the database's directory: both
	// locks would then be the same sidecar, and SQLite's is not re-entrant.
	lockExports bool
	// outNames are out_dir's studio JSON files by studio, read once for the
	// forgotten records.
	outNames map[string][]string
}

type runLogSig struct {
	size   int64
	mod    time.Time
	exists bool
}

func forgetCore(ctx context.Context, c *config.Config, o forgetOpts) (forgetResult, error) {
	res := forgetResult{Mode: "forget", Applied: o.apply, All: o.all, Studios: []forgetStudio{}, Swept: []string{}, withFiles: o.files}
	if o.argErr != nil {
		return res, o.argErr
	}
	if o.restore {
		return restoreCore(ctx, c, o)
	}
	if err := checkForgetArgs(o); err != nil {
		return res, err
	}

	s, err := openForgetStore(c, o)
	if err != nil {
		return res, err
	}
	defer s.close()
	res.Store = s.ref

	targets, err := s.targets(c)
	if err != nil {
		return res, err
	}
	res.Skipped = s.skipped()

	if o.makePlan {
		res.madePlan = &forgetPlan{prints: map[store.StudioKey]string{}}
	}
	var present, orphans []int
	for _, t := range targets {
		var state string
		if o.makePlan || o.planned != nil {
			// Before the counts: a change in between must not go unnoticed.
			if state, err = s.dataPrint(t.key); err != nil {
				return res, err
			}
		}
		entry, ok, err := s.describe(t)
		if err != nil {
			return res, err
		}
		if !ok {
			entry.Status = forgetNotFound
			if marked, err := s.st.InFlight(t.key); err != nil {
				return res, err
			} else if marked {
				entry.Status = forgetWouldClearMark
				orphans = append(orphans, len(res.Studios))
			}
		} else {
			entry.Status = forgetWouldRemove
			present = append(present, len(res.Studios))
		}
		if entry.Status != forgetNotFound && o.makePlan {
			res.madePlan.prints[t.key] = state
		}
		if entry.Status != forgetNotFound && o.planned.differs(t.key, state) {
			entry = forgetStudio{URL: entry.URL, Name: entry.Name, Status: forgetChanged, Error: forgetChangedReason}
			at := len(res.Studios)
			present, orphans = dropValue(present, at), dropValue(orphans, at)
		}
		res.Studios = append(res.Studios, entry)
	}
	if o.all {
		more, err := s.orphanMarks(&res)
		if err != nil {
			return res, err
		}
		orphans = append(orphans, more...)
	}
	res.Totals = totalsOf(res.Studios)

	if o.all && s.db != nil && len(present) > 0 {
		dbInfo := databaseInfo(s.ref.Path)
		res.Database = &dbInfo
	}
	if len(present) == 0 && len(orphans) == 0 {
		if o.planned != nil {
			return res, nil // every studio says why
		}
		if o.all {
			return res, withCode(codeInvalidArgs, fmt.Errorf("the store at %s holds no studios; nothing to forget", s.ref.Path))
		}
		return res, withCode(codeInvalidArgs, fmt.Errorf("none of the studios named is in the library at %s; nothing to forget", s.ref.Path))
	}
	if !o.apply {
		return res, nil
	}
	if o.all && !o.yes {
		return res, refuseForget(refusalNotConfirmed, "--all --apply needs --yes (or, in text mode at a terminal, typing DELETE)")
	}

	if len(present) == 0 {
		// Nothing is stored for these studios: no trash, no sweep.
		err = s.clearMarks(ctx, &res, orphans)
		res.Totals = totalsOf(res.Studios)
		return res, err
	}

	// Before the space check: freeing old trash may be what makes the copy fit.
	if o.planned == nil { // a plan does not list what a sweep would delete
		res.Swept = sweepTrash(forgetTrashRoot(), forgetNow())
	}
	if res.Database != nil {
		dbInfo := databaseInfo(s.ref.Path)
		res.Database = &dbInfo
		if dbInfo.FreeBytes != nil && *dbInfo.FreeBytes < uint64(dbInfo.Bytes) {
			return res, refuseForget(refusalNoSpace, fmt.Sprintf("copying the database needs about %s but only %s is free under %s",
				humanBytes(uint64(dbInfo.Bytes)), humanBytes(*dbInfo.FreeBytes), forgetTrashRoot()))
		}
	}
	err = s.apply(ctx, &res, present)
	res.Totals = totalsOf(res.Studios)
	if err == nil {
		err = s.clearMarks(ctx, &res, orphans)
		res.Totals = totalsOf(res.Studios)
	}
	return res, err
}

// differs is false for a nil plan.
func (p *forgetPlan) differs(key store.StudioKey, state string) bool {
	return p != nil && p.prints[key] != state
}

func dropValue(list []int, n int) []int {
	return slices.DeleteFunc(list, func(i int) bool { return i == n })
}

func checkForgetArgs(o forgetOpts) error {
	switch {
	case o.planned != nil:
		if len(o.keys) == 0 || o.all || o.files || len(o.urls)+len(o.creators) > 0 {
			return withCode(codeInvalidArgs, errors.New("a plan is applied to studios that are in it, and to nothing else"))
		}
	case o.all && (len(o.urls) > 0 || len(o.creators) > 0):
		return withCode(codeInvalidArgs, errors.New("--all cannot be combined with studio URLs or --creator"))
	case !o.all && len(o.urls) == 0 && len(o.creators) == 0:
		return withCode(codeInvalidArgs, errors.New("nothing to forget: pass a studio URL, --creator <name>, or --all"))
	}
	return nil
}

func openForgetStore(c *config.Config, o forgetOpts) (*forgetSession, error) {
	s := &forgetSession{o: o}
	s.outDir = o.outDir
	if s.outDir == "" && c != nil {
		s.outDir = c.OutDir
	}
	if s.outDir == "" {
		s.outDir = "."
	}
	if dbPath := dbPathFor(c, o.db); dbPath != "" {
		abs, err := filepath.Abs(dbPath)
		if err != nil {
			return nil, err
		}
		// Never create the database just to find it empty.
		if _, err := os.Stat(abs); err != nil {
			return nil, withCode(codeInvalidArgs, fmt.Errorf("no database at %s; nothing to forget", abs))
		}
		db, err := openForgetDB(abs, o.apply || o.forApply)
		if err != nil {
			return nil, err
		}
		s.db, s.st = db, db
		s.ref = forgetStoreRef{Kind: "sqlite", Path: abs}
		if o.files {
			s.exports = store.NewFlat(s.outDir, nil)
			if _, err = s.exports.Index(); err != nil {
				_ = db.Close()
				return nil, err
			}
			s.lockExports = !sameDir(s.outDir, filepath.Dir(abs))
		}
		return s, nil
	}
	abs, err := filepath.Abs(s.outDir)
	if err != nil {
		return nil, err
	}
	s.flat = store.NewFlat(abs, nil)
	s.st = s.flat
	s.ref = forgetStoreRef{Kind: "flat", Path: abs}
	if s.idx, err = s.flat.Index(); err != nil {
		return nil, err
	}
	if s.runs, err = s.flat.Runs(); err != nil {
		return nil, err
	}
	return s, nil
}

// openForgetDB opens an existing database: migrated for a run that writes, and
// read-only for a dry run, which must not change it. An older schema stops a
// dry run, since its queries need the current one.
func openForgetDB(path string, write bool) (*store.SQLite, error) {
	if write {
		db, err := store.NewSQLite(path)
		if err != nil {
			return nil, fmt.Errorf("opening database: %w", err)
		}
		return db, nil
	}
	db, err := store.OpenSQLiteExisting(path)
	if schemaIsOlder(err) {
		return nil, fmt.Errorf("%s: %w. A dry run only reads the database, so it was left as it is; --apply upgrades it before forgetting or restoring", path, err)
	}
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}
	return db, nil
}

// orphanMarks adds an entry for every mark --all finds on a studio the store
// holds nothing else for: a scrape killed before its first save leaves one,
// and no forget target reaches it.
func (s *forgetSession) orphanMarks(res *forgetResult) ([]int, error) {
	marks, err := s.st.InFlightStudios()
	if err != nil {
		return nil, err
	}
	var out []int
	for _, m := range marks {
		if _, present, err := s.footprint(store.KeyFor(m.StudioURL)); err != nil {
			return nil, err
		} else if present {
			continue
		}
		out = append(out, len(res.Studios))
		res.Studios = append(res.Studios, forgetStudio{URL: store.KeyFor(m.StudioURL).String(), Status: forgetWouldClearMark})
	}
	return out, nil
}

// clearMarks clears the marks of the studios at idx under each studio's lock.
// A studio stored again since the preview keeps its mark: the scrape that
// stored it may be the cut-off one, and without the mark its next run would
// stop early at the stored scenes. It is not_removed, so the run fails once
// every other mark is cleared.
func (s *forgetSession) clearMarks(ctx context.Context, res *forgetResult, idx []int) error {
	var kept error
	for _, i := range idx {
		st := &res.Studios[i]
		key := store.KeyFor(st.URL)
		unlock, err := s.st.LockContext(ctx, key)
		if err != nil {
			return err
		}
		if s.flat != nil {
			// The index and run log were read before the lock.
			_, err = s.flat.Refresh()
			if err == nil {
				err = s.refreshFlatRuns()
			}
		}
		var present, changed bool
		if err == nil {
			_, present, err = s.footprint(key)
		}
		if err == nil && s.o.planned != nil {
			var state string
			state, err = s.dataPrint(key)
			changed = s.o.planned.differs(key, state)
		}
		if err == nil && !present && !changed {
			err = s.st.ClearInFlight(key)
		}
		_ = unlock.Close()
		if err != nil {
			return err
		}
		if changed {
			st.Status, st.Error = forgetChanged, forgetChangedReason
			continue
		}
		if present {
			st.Status, st.Error = forgetNotRemoved, "stored again since the preview; its interrupted-scrape mark was kept"
			if kept == nil {
				kept = fmt.Errorf("%s was stored again since the preview, so it was not forgotten and its interrupted-scrape mark was kept", st.URL)
			}
			continue
		}
		st.Status = forgetMarkCleared
	}
	return kept
}

func (s *forgetSession) close() {
	if s.db != nil {
		_ = s.db.Close()
	}
}

// skipped names the .json files --all leaves alone: those that are not studio
// files, and studio files that name no studio and sit at no studio's name.
func (s *forgetSession) skipped() []string {
	if s.flat == nil || !s.o.all {
		return nil
	}
	claimed := map[string]bool{}
	keys, err := s.storedKeys()
	if err != nil {
		return nil
	}
	for _, k := range keys {
		files, err := s.flat.StudioFiles(k)
		if err != nil {
			continue
		}
		for _, f := range files {
			claimed[f.Path] = true
		}
	}
	out := append([]string(nil), s.idx.Skipped...)
	for _, p := range s.idx.Unowned() {
		if !claimed[p] {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// targets resolves the operator's input to studio keys, de-duplicated. A typed
// URL goes through the scraper's preferred spelling, as scrape stores it; the
// spelling as typed is the fallback when only that is stored.
func (s *forgetSession) targets(c *config.Config) ([]forgetTarget, error) {
	var out []forgetTarget
	seen := map[store.StudioKey]bool{}
	add := func(t forgetTarget) {
		if !seen[t.key] {
			seen[t.key] = true
			out = append(out, t)
		}
	}
	for _, k := range s.o.keys {
		add(forgetTarget{key: k})
	}
	if s.o.all {
		keys, err := s.storedKeys()
		if err != nil {
			return nil, err
		}
		for _, k := range keys {
			add(forgetTarget{key: k})
		}
		return out, nil
	}

	inputs := append([]string(nil), s.o.urls...)
	if len(s.o.creators) > 0 {
		list, err := loadCreatorsFrom(c, s.o.creatorsDir)
		if err != nil {
			return nil, withCode(codeConfig, err)
		}
		for _, name := range s.o.creators {
			cr, err := creators.Find(list, name)
			if err != nil {
				return nil, withCode(codeInvalidArgs, err)
			}
			// Every store, enabled or not: a disabled one may still hold data.
			inputs = append(inputs, cr.URLs()...)
		}
	}
	for _, in := range inputs {
		typed := normalizeInputURL(in)
		if strings.TrimSpace(typed) == "" {
			return nil, withCode(codeInvalidArgs, fmt.Errorf("empty studio URL"))
		}
		key := store.KeyFor(scraper.PreferredStudioURL(typed))
		if raw := store.KeyFor(typed); raw != key {
			if _, ok, err := s.footprint(key); err == nil && !ok {
				if _, rawOK, err := s.footprint(raw); err == nil && rawOK {
					key = raw
				} else if err == nil {
					// A studio with only a mark is stored under the spelling its scrape used.
					if m, _ := s.st.InFlight(key); !m {
						if rm, _ := s.st.InFlight(raw); rm {
							key = raw
						}
					}
				}
			}
		}
		add(forgetTarget{input: in, key: key})
	}
	return out, nil
}

func (s *forgetSession) storedKeys() ([]store.StudioKey, error) {
	if s.db != nil {
		return s.db.StoredKeys()
	}
	keys := s.idx.Keys()
	have := map[store.StudioKey]bool{}
	for _, k := range keys {
		have[k] = true
	}
	for _, r := range s.runs {
		if k := store.KeyFor(r.StudioURL); !have[k] {
			have[k] = true
			keys = append(keys, k)
		}
	}
	return keys, nil
}

func (s *forgetSession) footprint(key store.StudioKey) (store.Footprint, bool, error) {
	var fp store.Footprint
	var err error
	if s.db != nil {
		fp, err = s.db.Footprint(key)
	} else {
		fp, err = s.flat.Footprint(s.runs, key)
	}
	return fp, err == nil && fp.Present(), err
}

// exportFiles names the files --files would remove for key: JSON exports that
// name the studio and their CSV siblings, or (flat) the store files' CSVs.
func (s *forgetSession) exportFiles(key store.StudioKey) ([]string, error) {
	if !s.o.files {
		return nil, nil
	}
	src, dir := s.flat, s.ref.Path
	if s.db != nil {
		src, dir = s.exports, s.outDir
	}
	files, err := src.StudioFiles(key)
	if err != nil {
		return nil, err
	}
	var jsons []string
	for _, f := range files {
		jsons = append(jsons, f.Path)
	}
	sort.Strings(jsons)
	var out []string
	if s.db != nil {
		out = append(out, jsons...)
	}
	seen := map[string]bool{}
	for _, p := range out {
		seen[p] = true
	}
	csvs := []string{filepath.Join(dir, store.Slugify(key.String())+".csv")}
	for _, j := range jsons {
		csvs = append(csvs, strings.TrimSuffix(j, ".json")+".csv")
	}
	for _, p := range csvs {
		if seen[p] {
			continue
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out, nil
}

func (s *forgetSession) describe(t forgetTarget) (forgetStudio, bool, error) {
	e := forgetStudio{Input: t.input, URL: t.key.String()}
	fp, ok, err := s.footprint(t.key)
	if err != nil {
		return e, false, err
	}
	if !ok {
		return e, false, nil
	}
	if fp.Studio != nil {
		e.Name = fp.Studio.Name
	}
	e.Scenes, e.SoftDeleted, e.PriceSnapshots, e.Runs, e.Torrents = fp.Scenes, fp.SoftDeleted, fp.PriceSnapshots, fp.Runs, fp.Torrents
	if e.Files, err = s.storeFiles(t.key); err != nil {
		return e, false, err
	}
	if e.Exports, err = s.exportFiles(t.key); err != nil {
		return e, false, err
	}
	return e, true, nil
}

func totalsOf(studios []forgetStudio) forgetTotals {
	var t forgetTotals
	for _, s := range studios {
		switch s.Status {
		case forgetNotFound:
			t.NotFound++
			continue
		case forgetNotRemoved, forgetWouldClearMark, forgetMarkCleared, forgetChanged:
			continue
		}
		t.Studios++
		t.Scenes += s.Scenes
		t.PriceSnapshots += s.PriceSnapshots
		t.Runs += s.Runs
		t.Torrents += s.Torrents
		t.Exports += len(s.Exports)
	}
	return t
}

func databaseInfo(path string) forgetDatabase {
	d := forgetDatabase{Path: path}
	for _, p := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(p); err == nil {
			d.Bytes += fi.Size()
		}
	}
	if free, ok := forgetFree(existingAncestor(forgetTrashRoot())); ok {
		d.FreeBytes = &free
	}
	return d
}

func existingAncestor(dir string) string {
	for {
		if _, err := os.Stat(dir); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

func humanBytes(n uint64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := uint64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// lockStudio takes the studio lock, and the exports' lock in out_dir when
// --files touches a directory with its own sidecars.
func (s *forgetSession) lockStudio(ctx context.Context, key store.StudioKey) (func(), error) {
	l, err := s.st.LockContext(ctx, key)
	if err != nil {
		return nil, err
	}
	if s.exports == nil || !s.lockExports {
		return func() { _ = l.Close() }, nil
	}
	l2, err := s.exports.LockContext(ctx, key)
	if err != nil {
		_ = l.Close()
		return nil, err
	}
	return func() { _ = l2.Close(); _ = l.Close() }, nil
}

func renderForget(w io.Writer, res forgetResult) {
	if res.Mode == "restore" {
		renderRestore(w, res)
		return
	}
	if res.Store.Kind == "" {
		return
	}
	if res.Store.Kind == "sqlite" {
		_, _ = fmt.Fprintf(w, "Store: SQLite database %s\n", res.Store.Path)
	} else {
		_, _ = fmt.Fprintf(w, "Store: JSON files in %s\n", res.Store.Path)
	}
	if !res.Applied && !res.confirming {
		_, _ = fmt.Fprint(w, "\n--- DRY RUN (pass --apply to forget these studios) ---\n")
	}
	_, _ = fmt.Fprintln(w)
	if res.All {
		_, _ = fmt.Fprintf(w, "Every studio in the store: %d\n", res.Totals.Studios)
		for _, p := range res.Skipped {
			_, _ = fmt.Fprintf(w, "  left alone, not a studio file: %s\n", p)
		}
	} else {
		for _, st := range res.Studios {
			renderForgetStudio(w, st)
		}
	}
	for _, st := range res.Studios {
		if st.Error != "" && res.All {
			_, _ = fmt.Fprintf(w, "  %s: %s\n", st.URL, st.Error)
		}
	}
	t := res.Totals
	verb := "Would forget"
	if res.Applied {
		verb = "Forgot"
	}
	marks := 0
	for _, st := range res.Studios {
		if st.Status == forgetWouldClearMark || st.Status == forgetMarkCleared {
			marks++
		}
	}
	_, _ = fmt.Fprintln(w)
	if t.Studios > 0 || (t.NotFound == 0 && marks == 0) {
		_, _ = fmt.Fprintf(w, "%s %d studio(s): %d scene(s), %d price snapshot(s), %d run record(s)", verb, t.Studios, t.Scenes, t.PriceSnapshots, t.Runs)
		if t.Torrents > 0 {
			_, _ = fmt.Fprintf(w, ", %d torrent(s)", t.Torrents)
		}
		if t.Exports > 0 {
			_, _ = fmt.Fprintf(w, ", %d exported file(s)", t.Exports)
		}
		_, _ = fmt.Fprintln(w, ".")
	}
	if marks > 0 && res.All {
		_, _ = fmt.Fprintf(w, "%d studio(s) with only an interrupted-scrape mark; %s\n", marks, markVerdict(res.Applied))
	}
	if t.NotFound > 0 {
		_, _ = fmt.Fprintf(w, "%d not in the library.\n", t.NotFound)
	}
	if d := res.Database; d != nil {
		free := "unknown"
		if d.FreeBytes != nil {
			free = humanBytes(*d.FreeBytes)
		}
		if d.Copy != "" {
			_, _ = fmt.Fprintf(w, "Database copied to %s (%s).\n", d.Copy, humanBytes(uint64(d.Bytes)))
			switch {
			case d.Reclaimed:
				_, _ = fmt.Fprintf(w, "Space reclaimed: the database is now %s.\n", humanBytes(uint64(d.BytesAfter)))
			case d.ReclaimError != "":
				_, _ = fmt.Fprintf(w, "warning: the forget is done, but the database could not be shrunk: %s\n", d.ReclaimError)
			}
		} else {
			_, _ = fmt.Fprintf(w, "The database (%s) is copied into the trash first; %s free there.\n", humanBytes(uint64(d.Bytes)), free)
		}
	}
	if t.Studios > 0 && !res.withFiles && !res.Applied {
		_, _ = fmt.Fprintln(w, "Exported files are left alone (pass --files to remove them too).")
	}
	if res.Trash != "" {
		_, _ = fmt.Fprintf(w, "Trash: %s\n", res.Trash)
		_, _ = fmt.Fprintf(w, "Undo: fss forget --restore %s --apply\n", filepath.Base(res.Trash))
	}
	if len(res.Swept) > 0 {
		_, _ = fmt.Fprintf(w, "Swept %d trash folder(s) older than 30 days: %s\n", len(res.Swept), strings.Join(res.Swept, ", "))
	}
	if len(res.Pruned) > 0 {
		_, _ = fmt.Fprintf(w, "Unused names pruned: %s\n", describeCounts(res.Pruned))
	}
}

func renderForgetStudio(w io.Writer, st forgetStudio) {
	if st.Status == forgetNotFound {
		label := st.Input
		if label == "" {
			label = st.URL
		}
		_, _ = fmt.Fprintf(w, "  %s: not in the library\n", label)
		return
	}
	if st.Status == forgetWouldClearMark || st.Status == forgetMarkCleared {
		_, _ = fmt.Fprintf(w, "  %s\n    only an interrupted-scrape mark; %s\n", st.URL, markVerdict(st.Status == forgetMarkCleared))
		if st.Error != "" {
			_, _ = fmt.Fprintf(w, "    error: %s\n", st.Error)
		}
		return
	}
	if st.Name != "" {
		_, _ = fmt.Fprintf(w, "  %s\n    %s\n", st.Name, st.URL)
	} else {
		_, _ = fmt.Fprintf(w, "  %s\n", st.URL)
	}
	line := fmt.Sprintf("%d scene(s)", st.Scenes)
	if st.SoftDeleted > 0 {
		line += fmt.Sprintf(" (%d soft-deleted)", st.SoftDeleted)
	}
	line += fmt.Sprintf(", %d price snapshot(s), %d run record(s)", st.PriceSnapshots, st.Runs)
	if st.Torrents > 0 {
		line += fmt.Sprintf(", %d torrent(s)", st.Torrents)
	}
	_, _ = fmt.Fprintf(w, "    %s\n", line)
	for _, f := range st.Files {
		_, _ = fmt.Fprintf(w, "    store file: %s\n", f)
	}
	for _, f := range st.Exports {
		_, _ = fmt.Fprintf(w, "    exported file: %s\n", f)
	}
	switch st.Status {
	case forgetNotRemoved:
		_, _ = fmt.Fprintln(w, "    not removed")
	}
	if st.Error != "" {
		_, _ = fmt.Fprintf(w, "    error: %s\n", st.Error)
	}
}

// trashScrapedAt is the scrapedAt a trash file carries: the studio's last
// scrape, so a restore sets last_scraped_at back rather than to now.
func trashScrapedAt(st *models.Studio) time.Time {
	if st != nil && st.LastScrapedAt != nil {
		return *st.LastScrapedAt
	}
	return time.Time{}
}

func markVerdict(applied bool) string {
	if applied {
		return "cleared"
	}
	return "--apply clears it"
}
