package bridge

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// libraryRunner is the part of the real runner that writes fss's config or
// imports; tests provide a fake.
type libraryRunner interface {
	ConfigInit(ctx context.Context, db string) (fssrunner.ConfigInitResult, error)
	ConfigSet(ctx context.Context, key, value string, unset bool) (fssrunner.ConfigSetResult, error)
	Import(ctx context.Context, dir string, dryRun bool) (fssrunner.ImportSummary, error)
}

// States of one value in fss's config.
const (
	CfgAbsent     = "absent"     // the file does not name it: fss uses its default
	CfgSet        = "set"        // named in the file
	CfgUnreadable = "unreadable" // fss could not read the file
)

// Database states; CfgAbsent and CfgUnreadable apply too.
const (
	DBOff     = "off"     // db: "" on purpose, flat files only
	DBDefault = "default" // the standard location
	DBCustom  = "custom"  // a path
)

// Setup steps, derived from fss's config on every start; nothing about them is
// stored by the app except the "Not now" answer.
const (
	StepNew        = "new"        // no config file: a new user
	StepChoose     = "choose"     // a config without a database: ask, never switch silently
	StepReady      = "ready"      // a database is configured
	StepUnreadable = "unreadable" // fss cannot read its config; nothing is written
)

const importTimeout = 6 * time.Hour

// IntSetting is a number from the config.
type IntSetting struct {
	State string `json:"state"`
	Value int    `json:"value"`
}

// ListSetting is a comma-separated list from the config.
type ListSetting struct {
	State  string   `json:"state"`
	Values []string `json:"values"`
}

// TextSetting is a string from the config.
type TextSetting struct {
	State string `json:"state"`
	Value string `json:"value"`
}

// DatabaseSetting is the `db:` key. Absent and DBOff differ in fss, so they
// differ here.
type DatabaseSetting struct {
	State string `json:"state"`
	Path  string `json:"path"`
}

// ExportFolder is where fss writes studio files. A relative folder follows
// whatever folder fss is started from, so the app holds back everything that
// depends on it until the user picks an absolute one.
type ExportFolder struct {
	// Ready: out_dir is an absolute path.
	Ready bool `json:"ready"`
	// Value is out_dir as fss reads it; "." when the config does not name one.
	Value string `json:"value"`
	// Suggested is the export folder next to the library, from fss.
	Suggested string `json:"suggested"`
	// UpdatesHeld: an update would write files there, so it cannot start.
	UpdatesHeld bool `json:"updatesHeld"`
}

// CodeExportFolderNeeded: the export folder is not an absolute path yet.
const CodeExportFolderNeeded = "export_folder_needed"

const exportFolderMessage = "Exported files need a folder. Choose one first."

func exportFolderOf(cg fssrunner.ConfigGetResult) ExportFolder {
	v, _ := cg.Values["out_dir"].Value.(string)
	out := ExportFolder{Ready: filepath.IsAbs(v), Value: v, Suggested: cg.DefaultOutDir}
	o, _ := cg.Values["output"].Value.(string)
	out.UpdatesHeld = !out.Ready && (cg.Database == "" || len(splitFormats(o)) > 0)
	return out
}

// CodeLibraryPathRelative: db in the settings file is a relative path.
const CodeLibraryPathRelative = "library_path_relative"

// libraryPathHeld: a relative db path follows the folder fss starts in, which
// for the app is not the folder a command-line user meant.
func libraryPathHeld(cg fssrunner.ConfigGetResult) bool {
	return cg.Database != "" && !filepath.IsAbs(cg.Database)
}

func libraryPathError(cg fssrunner.ConfigGetResult) error {
	if !libraryPathHeld(cg) {
		return nil
	}
	return &BridgeError{Kind: KindCommand, Code: CodeLibraryPathRelative, Message: "The library file's path in the settings file is relative, so the app cannot tell which folder it means. Set it to a full path in " + cg.Path + "."}
}

// needExportFolder fails unless fss's out_dir is an absolute path.
func needExportFolder(ctx context.Context, r Runner) error {
	cg, err := r.ConfigGet(ctx)
	if err != nil {
		return errOrNil(err)
	}
	if !exportFolderOf(cg).Ready {
		return &BridgeError{Kind: KindCommand, Code: CodeExportFolderNeeded, Message: exportFolderMessage}
	}
	return nil
}

// LibrarySettings is fss's config as fss itself reads it (`fss config get`).
type LibrarySettings struct {
	Path       string          `json:"path"`
	Exists     bool            `json:"exists"`
	Unreadable bool            `json:"unreadable"`
	Error      *BridgeError    `json:"error"`
	Delay      IntSetting      `json:"delay"`
	Output     ListSetting     `json:"output"`
	Database   DatabaseSetting `json:"database"`
	OutDir     TextSetting     `json:"outDir"`
	// ExportFolder is OutDir judged for the app: relative means held back.
	ExportFolder ExportFolder `json:"exportFolder"`
	// LibraryPathHeld: db is a relative path, so everything that reads or
	// writes the library is held back until it is a full path.
	LibraryPathHeld bool `json:"libraryPathHeld"`
	// DatabaseFile is where scrapes are saved, "" without a database;
	// DefaultDatabase is the standard location.
	DatabaseFile    string `json:"databaseFile"`
	DatabaseExists  bool   `json:"databaseExists"`
	DefaultDatabase string `json:"defaultDatabase"`
	// Step is the setup step this config puts the app in; NotNow is the
	// user's "Not now" to the database question.
	Step   string `json:"step"`
	NotNow bool   `json:"notNow"`
}

// LibrarySettings asks fss for its settings. It makes no network request and
// changes nothing. An unreadable config is a result, not an error.
func (s *Service) LibrarySettings(ctx context.Context) (LibrarySettings, error) {
	r, err := s.current()
	if err != nil {
		return LibrarySettings{}, errOrNil(err)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	cg, err := r.ConfigGet(ctx)
	out := s.librarySettings(cg, err)
	s.logf("library: step=%s config=%s exists=%v db=%s database=%q", out.Step, out.Path, out.Exists, out.Database.State, out.DatabaseFile)
	if out.Error != nil && !out.Unreadable {
		return out, out.Error
	}
	return out, nil
}

func (s *Service) librarySettings(cg fssrunner.ConfigGetResult, err error) LibrarySettings {
	s.mu.Lock()
	notNow := s.settings.DatabaseNotNow
	s.mu.Unlock()
	out := LibrarySettings{Path: cg.Path, Exists: cg.Exists, NotNow: notNow, DefaultDatabase: cg.DefaultDatabase}
	if err != nil {
		out.Error = MapError(err)
		var ce *fssrunner.CommandError
		if errors.As(err, &ce) && ce.Code == fssrunner.CodeConfig {
			u := CfgUnreadable
			out.Unreadable, out.Step = true, StepUnreadable
			out.Delay, out.Output, out.Database, out.OutDir = IntSetting{State: u}, ListSetting{State: u}, DatabaseSetting{State: u}, TextSetting{State: u}
		}
		return out
	}
	state := func(v fssrunner.ConfigValue) string {
		if v.Set {
			return CfgSet
		}
		return CfgAbsent
	}
	str := func(v fssrunner.ConfigValue) string { s, _ := v.Value.(string); return s }

	d := cg.Values["delay"]
	n, _ := d.Value.(float64)
	out.Delay = IntSetting{State: state(d), Value: int(n)}
	o := cg.Values["output"]
	out.Output = ListSetting{State: state(o), Values: splitFormats(str(o))}
	od := cg.Values["out_dir"]
	out.OutDir = TextSetting{State: state(od), Value: str(od)}
	out.ExportFolder = exportFolderOf(cg)

	db := cg.Values["db"]
	switch v := str(db); {
	case !db.Set:
		out.Database = DatabaseSetting{State: CfgAbsent}
	case v == "":
		out.Database = DatabaseSetting{State: DBOff}
	case v == "default" || v == "true":
		out.Database = DatabaseSetting{State: DBDefault}
	default:
		out.Database = DatabaseSetting{State: DBCustom, Path: v}
	}
	out.DatabaseFile, out.DatabaseExists = cg.Database, cg.DatabaseExists
	out.LibraryPathHeld = libraryPathHeld(cg)
	switch {
	case !cg.Exists:
		out.Step = StepNew
	case cg.Database != "":
		out.Step = StepReady
	default:
		out.Step = StepChoose
	}
	return out
}

func splitFormats(v string) []string {
	out := []string{}
	for _, f := range strings.Split(v, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func (s *Service) library() (Runner, libraryRunner, error) {
	r, err := s.current()
	if err != nil {
		return nil, nil, errOrNil(err)
	}
	lr, ok := r.(libraryRunner)
	if !ok {
		return nil, nil, &BridgeError{Kind: KindInternal, Message: "This build cannot change fss's settings."}
	}
	return r, lr, nil
}

// SetUpLibrary is a new user's first step: `fss config init --db`, so the
// database is on and file output stays at its default. It never touches an
// existing config, and a failure leaves no file behind (fss writes it
// atomically).
func (s *Service) SetUpLibrary(ctx context.Context) (LibrarySettings, error) {
	r, lr, err := s.library()
	if err != nil {
		return LibrarySettings{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	before, err := r.ConfigGet(ctx)
	if err != nil {
		return s.librarySettings(before, err), errOrNil(err)
	}
	if before.Exists {
		return s.librarySettings(before, nil), &BridgeError{Kind: KindCommand, Code: "config_exists", Message: "fss already has a settings file, so nothing was changed."}
	}
	if _, err := lr.ConfigInit(ctx, ""); err != nil {
		return s.reread(ctx, r), setupError("Your library could not be set up. Nothing was changed.", err)
	}
	return s.confirmed(ctx, r, func(l LibrarySettings) bool { return l.Step == StepReady })
}

// UseDatabase turns the database on in an existing config with `fss config
// set db default`, which edits only that line. It is a no-op when one is
// already configured.
func (s *Service) UseDatabase(ctx context.Context) (LibrarySettings, error) {
	r, lr, err := s.library()
	if err != nil {
		return LibrarySettings{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	before, err := r.ConfigGet(ctx)
	if err != nil {
		return s.librarySettings(before, err), errOrNil(err)
	}
	if !before.Exists {
		return s.librarySettings(before, nil), &BridgeError{Kind: KindCommand, Code: "config_missing", Message: "There is no settings file yet."}
	}
	if before.Database == "" {
		if _, err := lr.ConfigSet(ctx, "db", "default", false); err != nil {
			return s.reread(ctx, r), setupError("The database could not be turned on. Your settings file was not changed.", err)
		}
	}
	l, err := s.confirmed(ctx, r, func(l LibrarySettings) bool { return l.Step == StepReady })
	if err == nil {
		_, _ = s.saveSetting(func(st *Settings) { st.DatabaseNotNow = false })
	}
	return l, err
}

// SetExportFolder saves the folder studio files are exported to, as an
// absolute path, with `fss config set out_dir`, and reads it back.
func (s *Service) SetExportFolder(ctx context.Context, dir string) (LibrarySettings, error) {
	if dir == "" || !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\r\n\u2028\u2029\u0085") {
		return LibrarySettings{}, &BridgeError{Kind: KindCommand, Code: "invalid_value", Message: "Choose a folder from the list. The path must be complete."}
	}
	return s.setKey(ctx, "out_dir", dir, func(l LibrarySettings) bool {
		return l.ExportFolder.Ready && filepath.Clean(l.ExportFolder.Value) == filepath.Clean(dir)
	})
}

// SetDatabaseOff writes db: "" — the flat store, chosen on purpose. The
// database file itself is left where it is.
// Turning it off is an answer to the database question, so it is not asked again.
func (s *Service) SetDatabaseOff(ctx context.Context) (LibrarySettings, error) {
	l, err := s.setKey(ctx, "db", "", func(l LibrarySettings) bool { return l.Database.State == DBOff })
	if err == nil {
		if _, serr := s.saveSetting(func(st *Settings) { st.DatabaseNotNow = true }); serr == nil {
			l.NotNow = true
		}
	}
	return l, err
}

// SetDelay sets the pause between page requests, in milliseconds.
func (s *Service) SetDelay(ctx context.Context, ms int) (LibrarySettings, error) {
	if ms < 0 || ms > 600_000 {
		return LibrarySettings{}, &BridgeError{Kind: KindCommand, Code: "invalid_value", Message: "Enter a delay between 0 and 600,000 milliseconds."}
	}
	return s.setKey(ctx, "delay", strconv.Itoa(ms), func(l LibrarySettings) bool { return l.Delay.State == CfgSet && l.Delay.Value == ms })
}

// SetOutput chooses which files a scrape writes: any of "json", "csv".
func (s *Service) SetOutput(ctx context.Context, formats []string) (LibrarySettings, error) {
	var keep []string
	for _, f := range []string{"json", "csv"} {
		for _, g := range formats {
			if g == f {
				keep = append(keep, f)
				break
			}
		}
	}
	want := strings.Join(keep, ",")
	return s.setKey(ctx, "output", want, func(l LibrarySettings) bool { return strings.Join(l.Output.Values, ",") == want })
}

func (s *Service) setKey(ctx context.Context, key, value string, ok func(LibrarySettings) bool) (LibrarySettings, error) {
	r, lr, err := s.library()
	if err != nil {
		return LibrarySettings{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	if _, err := lr.ConfigSet(ctx, key, value, false); err != nil {
		return s.reread(ctx, r), setupError("The setting was not changed.", err)
	}
	return s.confirmed(ctx, r, ok)
}

// confirmed re-reads the config through fss: a change only counts once fss
// itself reads it back.
func (s *Service) confirmed(ctx context.Context, r Runner, ok func(LibrarySettings) bool) (LibrarySettings, error) {
	cg, err := r.ConfigGet(ctx)
	l := s.librarySettings(cg, err)
	if err != nil {
		return l, errOrNil(err)
	}
	if !ok(l) {
		return l, &BridgeError{Kind: KindCommand, Code: "not_confirmed", Message: "fss did not read the change back as expected. Open the settings file to check it."}
	}
	return l, nil
}

func (s *Service) reread(ctx context.Context, r Runner) LibrarySettings {
	cg, err := r.ConfigGet(ctx)
	return s.librarySettings(cg, err)
}

// CodeNotChanged: a write fss refused or failed; Message is the app's own
// words, and fss's are in Detail.
const CodeNotChanged = "not_changed"

func setupError(msg string, err error) error {
	be := MapError(err)
	if be.Kind == KindBusy {
		return be
	}
	cause := be.Kind
	if be.Code != "" {
		cause += " / " + be.Code
	}
	return &BridgeError{Kind: KindCommand, Code: CodeNotChanged, Message: msg, Detail: joinDetail(cause, be.Message, be.Detail)}
}

// SetDatabaseNotNow remembers the answer to the database question, in the
// app's own settings file.
func (s *Service) SetDatabaseNotNow(on bool) (Settings, error) {
	return s.saveSetting(func(st *Settings) { st.DatabaseNotNow = on })
}

func (s *Service) saveSetting(change func(*Settings)) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	change(&next)
	if err := s.store.save(next); err != nil {
		return s.settings, &BridgeError{Kind: KindSettings, Message: "Could not save the setting.", Detail: err.Error()}
	}
	s.settings = next
	return next, nil
}

// ImportPreview counts the studio files `fss import` would bring into the
// database from the configured output folder, without writing anything.
func (s *Service) ImportPreview(ctx context.Context) (fssrunner.ImportSummary, error) {
	return s.runImport(ctx, true)
}

// ImportLibrary imports the studio files in the output folder into the
// database. It merges, so running it again is safe.
func (s *Service) ImportLibrary(ctx context.Context) (fssrunner.ImportSummary, error) {
	return s.runImport(ctx, false)
}

func (s *Service) runImport(ctx context.Context, dryRun bool) (fssrunner.ImportSummary, error) {
	r, lr, err := s.library()
	if err != nil {
		return fssrunner.ImportSummary{}, err
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	cg, err := r.ConfigGet(cctx)
	cancel()
	if err != nil {
		return fssrunner.ImportSummary{}, errOrNil(err)
	}
	if cg.Database == "" {
		return fssrunner.ImportSummary{}, errNotSetUp
	}
	if err := libraryPathError(cg); err != nil {
		return fssrunner.ImportSummary{}, err
	}
	if !exportFolderOf(cg).Ready {
		return fssrunner.ImportSummary{}, &BridgeError{Kind: KindCommand, Code: CodeExportFolderNeeded, Message: exportFolderMessage}
	}
	dir, _ := cg.Values["out_dir"].Value.(string)
	s.mu.Lock()
	if s.run != nil || s.updating || s.importing || s.forgetting {
		s.mu.Unlock()
		return fssrunner.ImportSummary{}, busyError("fss is busy with something else. Try again when it has finished.")
	}
	if !dryRun {
		s.importing = true
	}
	s.mu.Unlock()
	if !dryRun {
		defer func() {
			s.mu.Lock()
			s.importing = false
			s.mu.Unlock()
		}()
	}
	timeout := callTimeout
	if !dryRun {
		timeout = importTimeout
	}
	// An app quit stops the import; fss saves studio by studio, so a rerun picks up.
	ictx, icancel := context.WithTimeout(s.ctx, timeout)
	defer icancel()
	stop := context.AfterFunc(ctx, icancel)
	defer stop()
	res, err := lr.Import(ictx, dir, dryRun)
	switch {
	case err != nil && dryRun:
		return res, setupError("Your studio files could not be read.", err)
	case err != nil:
		return res, setupError("The import did not finish. Studios already imported are kept, and importing again is safe.", err)
	}
	return res, nil
}
