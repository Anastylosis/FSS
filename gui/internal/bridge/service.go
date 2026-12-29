// Package bridge is the Wails service the frontend calls. It has no Wails
// imports: main wires events and error marshaling.
package bridge

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// The range of fss formatVersion (docs/json-output.md) this GUI understands.
const (
	MinFormatVersion = 1
	MaxFormatVersion = 1
)

// MinFssVersion is the oldest fss release this app supports. An unstamped
// development build ("dev") has no comparable version and is judged by
// Capabilities alone.
const MinFssVersion = "1.37.0"

// Startup states.
const (
	StateReady       = "ready"
	StateNotFound    = "fss_not_found"
	StateTooOld      = "fss_too_old"
	StateTooNew      = "fss_too_new"
	StateFailed      = "fss_failed"
	handshakeTimeout = 5 * time.Second
	capsTimeout      = 10 * time.Second
	configTimeout    = 30 * time.Second
	callTimeout      = 2 * time.Minute
)

// FssInfo is the handshake result.
type FssInfo struct {
	Version       string `json:"version"`
	Commit        string `json:"commit"`
	Date          string `json:"date"`
	Channel       string `json:"channel"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	FormatVersion int    `json:"formatVersion"`
}

// Status is everything the first screen needs.
type Status struct {
	State string `json:"state"`
	// OS is this app's runtime.GOOS, for install instructions.
	OS string `json:"os"`
	// Found, FssPath and Source describe where fss was located; Source is
	// "setting", "bundled" or "path".
	Found   bool   `json:"found"`
	FssPath string `json:"fssPath"`
	Source  string `json:"source"`
	// ConfiguredPath is the saved choice, set even when it no longer exists.
	ConfiguredPath   string       `json:"configuredPath"`
	Fss              *FssInfo     `json:"fss"`
	FormatSupported  bool         `json:"formatSupported"`
	MinFormatVersion int          `json:"minFormatVersion"`
	MaxFormatVersion int          `json:"maxFormatVersion"`
	MinFssVersion    string       `json:"minFssVersion"`
	Error            *BridgeError `json:"error"`
	// NeedsNewerFss: the formatVersion fits, but this fss is older than
	// MinFssVersion or predates commands the app needs (Capabilities says which).
	NeedsNewerFss bool                   `json:"needsNewerFss"`
	Capabilities  fssrunner.Capabilities `json:"capabilities"`
}

// ScrapeOptions are the inputs the screens control.
type ScrapeOptions struct {
	Targets []string `json:"targets"`
	Flags   []string `json:"flags"`
}

// ScrapeEvent carries one line of a run's stream. Seq counts from 1 within a run.
type ScrapeEvent struct {
	RunID string          `json:"runId"`
	Seq   int             `json:"seq"`
	Event fssrunner.Event `json:"event"`
}

// ScrapeFinished is the last event of a run.
type ScrapeFinished struct {
	RunID  string                 `json:"runId"`
	Seq    int                    `json:"seq"`
	Result fssrunner.ScrapeResult `json:"result"`
	Error  *BridgeError           `json:"error"`
}

// Event names for the frontend.
const (
	EventScrape         = "scrape:event"
	EventScrapeFinished = "scrape:finished"
)

// Config wires the service. Zero values get production defaults.
type Config struct {
	SettingsPath string
	NewRunner    func(path string) Runner
	Locate       Locator
	// LocateInstalled finds an fss installed outside the app.
	LocateInstalled func() (string, error)
	EmitEvent       func(ScrapeEvent)
	EmitFinished    func(ScrapeFinished)
	Logf            func(format string, args ...any)
	// OpenFile opens a file with its default application; RevealFile shows it
	// in the file manager. main wires OpenFile to Wails; tests inject both.
	OpenFile   func(path string) error
	RevealFile func(path string) error
	// Quit closes the window; ConfirmQuit calls it after the user agreed.
	Quit func()
}

// Service is bound to the frontend; every exported method is callable there.
type Service struct {
	store        settingsStore
	newRunner    func(string) Runner
	locate       Locator
	installed    func() (string, error)
	emitEvent    func(ScrapeEvent)
	emitFinished func(ScrapeFinished)
	logf         func(string, ...any)
	openFile     func(string) error
	revealFile   func(string) error

	ctx    context.Context
	cancel context.CancelFunc

	mu         sync.Mutex
	settings   Settings
	runner     Runner
	runnerPath string
	run        ScrapeRun
	updating   bool
	importing  bool
	forgetting bool
	forgetWhat string // "remove" or "undo" while forgetting
	quitOK     bool
	quit       func()
}

func New(c Config) *Service {
	s := &Service{
		store: settingsStore{path: c.SettingsPath}, newRunner: c.NewRunner, locate: c.Locate, installed: c.LocateInstalled,
		emitEvent: c.EmitEvent, emitFinished: c.EmitFinished, logf: c.Logf,
		openFile: c.OpenFile, revealFile: c.RevealFile, quit: c.Quit,
	}
	if s.openFile == nil {
		s.openFile = func(p string) error { return systemOpen(p, false) }
	}
	if s.revealFile == nil {
		s.revealFile = func(p string) error { return systemOpen(p, true) }
	}
	if s.logf == nil {
		s.logf = log.Printf
	}
	if s.newRunner == nil {
		s.newRunner = NewRealRunner
	}
	if s.locate == nil {
		s.locate = DefaultLocator(s.logf)
	}
	if s.installed == nil {
		s.installed = fssrunner.LocateInstalled
	}
	if s.emitEvent == nil {
		s.emitEvent = func(ScrapeEvent) {}
	}
	if s.emitFinished == nil {
		s.emitFinished = func(ScrapeFinished) {}
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())
	var err error
	if s.settings, err = s.store.load(); err != nil {
		s.logf("settings: %v", err)
	}
	return s
}

// ServiceShutdown stops a running scrape when the app quits.
func (s *Service) ServiceShutdown() error {
	s.cancel()
	return nil
}

func (s *Service) runnerFor(path string) Runner {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runner == nil || s.runnerPath != path {
		s.runner, s.runnerPath = s.newRunner(path), path
	}
	return s.runner
}

// current locates fss from the saved setting.
func (s *Service) current() (Runner, error) {
	s.mu.Lock()
	explicit := s.settings.FssPath
	s.mu.Unlock()
	path, _, err := s.locate(explicit)
	if err != nil {
		return nil, err
	}
	return s.runnerFor(path), nil
}

// probe locates fss at explicit (or by default when empty) and runs the
// offline handshake. It never writes settings.
func (s *Service) probe(ctx context.Context, explicit string) Status {
	st := Status{State: StateFailed, OS: runtime.GOOS, ConfiguredPath: explicit, MinFormatVersion: MinFormatVersion, MaxFormatVersion: MaxFormatVersion, MinFssVersion: MinFssVersion}
	path, source, err := s.locate(explicit)
	if err != nil {
		st.State, st.Error = StateNotFound, MapError(err)
		return st
	}
	st.Found, st.FssPath, st.Source = true, path, source
	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	hs, err := s.runnerFor(path).Handshake(hctx)
	if err != nil {
		st.Error = MapError(err)
		// Only a build without --offline rejects it as an argument error.
		if st.Error.Kind == KindCommand && st.Error.Code == fssrunner.CodeInvalidArgs {
			st.State = StateTooOld
		}
		return st
	}
	st.Fss = &FssInfo{
		Version: hs.Version, Commit: hs.Commit, Date: hs.Date, Channel: hs.Channel,
		OS: hs.OS, Arch: hs.Arch, FormatVersion: hs.FormatVersion,
	}
	st.FormatSupported = hs.Supported(MinFormatVersion, MaxFormatVersion)
	if st.FormatSupported {
		// Its own budget: three more process starts on a cold machine.
		cctx, ccancel := context.WithTimeout(ctx, capsTimeout)
		defer ccancel()
		caps, err := s.runnerFor(path).Capabilities(cctx)
		if err != nil {
			st.Error = MapError(err)
			return st
		}
		st.Capabilities = caps
		// formatVersion is still 1, but the library needs `config get`.
		st.NeedsNewerFss = !caps.ConfigEdit || fssBelowMinimum(hs.Version)
	}
	switch {
	case st.FormatSupported && st.NeedsNewerFss:
		st.State = StateTooOld
	case st.FormatSupported:
		st.State = StateReady
	case hs.FormatVersion < MinFormatVersion:
		st.State = StateTooOld
	default:
		st.State = StateTooNew
	}
	return st
}

func fssBelowMinimum(v string) bool {
	have, ok := parseSemver(v)
	need, _ := parseSemver(MinFssVersion)
	return ok && need.greater(have)
}

func (st Status) logLine() string {
	var b strings.Builder
	b.WriteString("startup: state=" + st.State)
	if st.Found {
		b.WriteString(" source=" + st.Source + " path=" + st.FssPath)
	}
	if st.Fss != nil {
		b.WriteString(" fss=" + st.Fss.Version + " formatVersion=" + strconv.Itoa(st.Fss.FormatVersion))
	}
	if st.Error != nil {
		b.WriteString(" error=" + st.Error.Error())
	}
	return b.String()
}

// Startup reports whether fss is usable. It makes no network request.
func (s *Service) Startup(ctx context.Context) Status {
	s.mu.Lock()
	explicit := s.settings.FssPath
	s.mu.Unlock()
	st := s.probe(ctx, explicit)
	s.logf("%s", st.logLine())
	return st
}

// SetFssPath validates a chosen fss by running the handshake, saves it when
// fss answered, and returns the new status. An empty path goes back to
// automatic lookup. A failed choice leaves the saved one untouched.
func (s *Service) SetFssPath(ctx context.Context, path string) (Status, error) {
	s.mu.Lock()
	busy, forgetting := s.run != nil, s.forgetting
	s.mu.Unlock()
	if busy {
		return Status{}, errOrNil(fssrunner.ErrBusy)
	}
	if forgetting {
		return Status{}, busyError("Studios are being removed or brought back. Change the program when that has finished.")
	}
	path = strings.TrimSpace(path)
	st := s.probe(ctx, path)
	if path != "" && st.Fss == nil && st.State != StateTooOld {
		return st, nil
	}
	save := path
	if path != "" {
		save = st.FssPath
	}
	s.mu.Lock()
	next := s.settings
	next.FssPath = save
	if err := s.store.save(next); err != nil {
		s.mu.Unlock()
		return st, &BridgeError{Kind: KindSettings, Message: "Could not save the setting.", Detail: err.Error()}
	}
	s.settings = next
	s.mu.Unlock()
	st.ConfiguredPath = save
	s.logf("%s", st.logLine())
	return st, nil
}

func (s *Service) GetSettings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Service) SetCheckForUpdates(on bool) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.settings
	next.CheckForUpdates = on
	if err := s.store.save(next); err != nil {
		return s.settings, &BridgeError{Kind: KindSettings, Message: "Could not save the setting.", Detail: err.Error()}
	}
	s.settings = next
	return next, nil
}

func call[T any](ctx context.Context, s *Service, f func(context.Context, Runner) (T, error)) (T, error) {
	var zero T
	r, err := s.current()
	if err != nil {
		return zero, errOrNil(err)
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	v, err := f(ctx, r)
	return v, errOrNil(err)
}

var errNotSetUp = &BridgeError{Kind: KindCommand, Code: CodeNotSetUp, Message: "The library is not set up yet."}

// configuredDB reports whether the database fss is configured with exists. No
// database configured is errNotSetUp. A read only asks for the database once
// both hold, so looking at the library never creates one.
func configuredDB(ctx context.Context, r Runner) (bool, error) {
	cg, err := r.ConfigGet(ctx)
	if err != nil {
		return false, err
	}
	if cg.Database == "" {
		return false, errNotSetUp
	}
	if err := libraryPathError(cg); err != nil {
		return false, err
	}
	return cg.DatabaseExists, nil
}

// ListStudios lists the configured library. With no database configured it
// fails with CodeNotSetUp; with one not created yet it is an empty page.
func (s *Service) ListStudios(ctx context.Context, query fssrunner.StudiosQuery) (fssrunner.StudiosResult, error) {
	return call(ctx, s, func(c context.Context, r Runner) (fssrunner.StudiosResult, error) {
		if query.DB == "" {
			exists, err := configuredDB(c, r)
			if err != nil || !exists {
				return emptyStudios(query), err
			}
		}
		return r.ListStudios(c, query)
	})
}

func emptyStudios(q fssrunner.StudiosQuery) fssrunner.StudiosResult {
	zero, more, limit := 0, false, q.Limit
	if limit == 0 {
		limit = 50
	}
	offset := q.Offset
	return fssrunner.StudiosResult{Total: &zero, Offset: &offset, Limit: &limit, HasMore: &more, Studios: []fssrunner.Studio{}}
}

// Scenes reads the configured database the same way ListStudios does.
func (s *Service) Scenes(ctx context.Context, query fssrunner.ScenesQuery) (fssrunner.ScenesResult, error) {
	return call(ctx, s, func(c context.Context, r Runner) (fssrunner.ScenesResult, error) {
		if query.Source.UseDB && query.Source.DB == "" {
			exists, err := configuredDB(c, r)
			if err != nil || !exists {
				return fssrunner.ScenesResult{Source: fssrunner.ScenesSource{Kind: "db"}, Offset: query.Offset, Limit: query.Limit, Scenes: []fssrunner.Scene{}}, err
			}
		}
		return r.Scenes(c, query)
	})
}

func (s *Service) Check(ctx context.Context, url string) (fssrunner.CheckResult, error) {
	return call(ctx, s, func(c context.Context, r Runner) (fssrunner.CheckResult, error) { return r.Check(c, url) })
}

func (s *Service) Creators(ctx context.Context) (fssrunner.CreatorsResult, error) {
	return call(ctx, s, func(c context.Context, r Runner) (fssrunner.CreatorsResult, error) { return r.Creators(c, "") })
}

func (s *Service) ConfigPath(ctx context.Context) (fssrunner.ConfigPathResult, error) {
	return call(ctx, s, func(c context.Context, r Runner) (fssrunner.ConfigPathResult, error) { return r.ConfigPath(c) })
}

// Doctor returns the filled result with no error when only checks failed:
// a failed call would drop the result on its way to the frontend.
func (s *Service) Doctor(ctx context.Context) (fssrunner.DoctorResult, error) {
	res, err := call(ctx, s, func(c context.Context, r Runner) (fssrunner.DoctorResult, error) { return r.Doctor(c) })
	if be := MapError(err); be != nil && be.Kind == KindCommand && len(res.Checks) > 0 {
		return res, nil
	}
	return res, err
}

// Version asks GitHub for the latest release; call it only on a user action
// or the startup update check.
func (s *Service) Version(ctx context.Context) (fssrunner.VersionResult, error) {
	return call(ctx, s, func(c context.Context, r Runner) (fssrunner.VersionResult, error) { return r.Version(c) })
}

// StartScrape starts one run and returns its ID. Events may reach the
// frontend before this returns.
func (s *Service) StartScrape(options ScrapeOptions) (string, error) {
	// A newline would split one target into two lines of the targets file.
	for _, t := range options.Targets {
		if strings.ContainsAny(t, "\r\n") {
			return "", &BridgeError{Kind: KindCommand, Code: "invalid_target", Message: "An address cannot contain a line break."}
		}
	}
	r, err := s.current()
	if err != nil {
		return "", errOrNil(err)
	}
	if err := checkFlags(options.Flags); err != nil {
		return "", err
	}
	// Unknown capabilities mean the plain run an old fss can do.
	cctx, cancel := context.WithTimeout(s.ctx, capsTimeout)
	caps, capsErr := r.Capabilities(cctx)
	cancel()
	if err := s.holdScrape(r, capsErr == nil && !caps.ConfigEdit); err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run != nil {
		return "", errOrNil(fssrunner.ErrBusy)
	}
	if s.updating {
		return "", busyError("fss is being updated. Start the update of your studios when it has finished.")
	}
	if s.importing {
		return "", busyError("Your studio files are being imported. Start the update when that has finished.")
	}
	if s.forgetting {
		return "", busyError("Studios are being removed or brought back. Start the update when that has finished.")
	}
	run, err := r.StartScrape(s.ctx, fssrunner.ScrapeOptions{
		Targets: options.Targets, Flags: options.Flags,
		Progress: caps.Progress, CancelOnStdinEOF: caps.StdinCancel,
	})
	if err != nil {
		return "", errOrNil(err)
	}
	s.run = run
	id := newRunID()
	go s.pump(id, run)
	return id, nil
}

// CodeConfigUnavailable: the settings could not be read just now.
const CodeConfigUnavailable = "config_unavailable"

// holdScrape fails closed: a run starts only when the settings say where it
// writes. A settings file fss cannot parse is left for the run to report, and
// an fss too old to have `config get` has nothing to read.
func (s *Service) holdScrape(r Runner, noConfigGet bool) error {
	if noConfigGet {
		return nil
	}
	cctx, cancel := context.WithTimeout(s.ctx, configTimeout)
	cg, err := r.ConfigGet(cctx)
	cancel()
	if err != nil {
		var ce *fssrunner.CommandError
		if errors.As(err, &ce) && ce.Code == fssrunner.CodeConfig {
			return nil
		}
		return &BridgeError{Kind: KindCommand, Code: CodeConfigUnavailable, Message: "The app could not read your settings just now. Try again in a moment.", Detail: err.Error()}
	}
	if exportFolderOf(cg).UpdatesHeld {
		return &BridgeError{Kind: KindCommand, Code: CodeExportFolderNeeded, Message: exportFolderMessage}
	}
	return libraryPathError(cg)
}

// checkFlags keeps the app's own choice of folders: the frontend cannot
// redirect a run to another library or export folder.
func checkFlags(flags []string) error {
	for _, f := range flags {
		for _, name := range []string{"--db", "--out-dir"} {
			if f == name || strings.HasPrefix(f, name+"=") {
				return &BridgeError{Kind: KindCommand, Code: "invalid_flag", Message: "That option cannot be used from the app."}
			}
		}
	}
	return nil
}

// StopScrape asks the running scrape to stop; it does nothing when idle.
func (s *Service) StopScrape() {
	s.mu.Lock()
	run := s.run
	s.mu.Unlock()
	if run != nil {
		run.Stop()
	}
}

// pump follows the runner's contract: range Events until closed, then Wait.
// The run is cleared before "finished" goes out so the frontend can start
// the next one from its handler.
func (s *Service) pump(id string, run ScrapeRun) {
	seq := 0
	for ev := range run.Events() {
		seq++
		s.emitEvent(ScrapeEvent{RunID: id, Seq: seq, Event: ev})
	}
	res, err := run.Wait()
	s.mu.Lock()
	s.run = nil
	s.mu.Unlock()
	s.emitFinished(ScrapeFinished{RunID: id, Seq: seq + 1, Result: res, Error: MapError(err)})
}

func newRunID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.Itoa(int(time.Now().UnixNano()))
	}
	return hex.EncodeToString(b[:])
}
