package bridge

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

// testOut is an absolute export folder on every OS.
var testOut = filepath.Join(os.TempDir(), "fss-out")
var testDB = filepath.Join(os.TempDir(), "fss-lib", "fss.db")

type fakeRunner struct {
	hs     fssrunner.Handshake
	hsErr  error
	doctor fssrunner.DoctorResult
	docErr error
	scrape func() (ScrapeRun, error)
	hsWait func(ctx context.Context)
	// cfg is what `config get` says; nil is a configured, existing database.
	cfg    *fssrunner.ConfigGetResult
	cfgErr error
	oldFss bool
	// noProgress plays an fss with the other additions but not --progress.
	noProgress bool
	listed     []fssrunner.StudiosQuery
	started    []fssrunner.ScrapeOptions
	// forget and restore answer `fss forget`; nil is an empty success.
	forget   func(ctx context.Context, o fssrunner.ForgetOptions) (fssrunner.ForgetResult, error)
	restore  func(name string, apply bool) (fssrunner.ForgetResult, error)
	fmu      sync.Mutex
	forgets  []fssrunner.ForgetOptions
	restores []string
}

func (f *fakeRunner) Handshake(ctx context.Context) (fssrunner.Handshake, error) {
	if f.hsWait != nil {
		f.hsWait(ctx)
		if ctx.Err() != nil {
			return fssrunner.Handshake{}, ctx.Err()
		}
	}
	return f.hs, f.hsErr
}
func (f *fakeRunner) Version(context.Context) (fssrunner.VersionResult, error) {
	return fssrunner.VersionResult{Version: "v9"}, nil
}
func (f *fakeRunner) Check(_ context.Context, u string) (fssrunner.CheckResult, error) {
	return fssrunner.CheckResult{URL: u, Supported: true}, nil
}
func (f *fakeRunner) ListStudios(_ context.Context, q fssrunner.StudiosQuery) (fssrunner.StudiosResult, error) {
	f.listed = append(f.listed, q)
	return fssrunner.StudiosResult{Count: 1}, nil
}
func (f *fakeRunner) ConfigGet(context.Context) (fssrunner.ConfigGetResult, error) {
	if f.cfg != nil || f.cfgErr != nil {
		var r fssrunner.ConfigGetResult
		if f.cfg != nil {
			r = *f.cfg
		}
		return r, f.cfgErr
	}
	return fssrunner.ConfigGetResult{
		Path: "/c", Exists: true, Database: testDB, DatabaseExists: true,
		Values: map[string]fssrunner.ConfigValue{"output": {Value: "json"}, "out_dir": {Set: true, Value: testOut}},
	}, nil
}
func (f *fakeRunner) Capabilities(context.Context) (fssrunner.Capabilities, error) {
	return fssrunner.Capabilities{ConfigEdit: !f.oldFss, TargetsFrom: !f.oldFss, Progress: !f.noProgress, StdinCancel: !f.noProgress, Forget: !f.oldFss}, nil
}
func (f *fakeRunner) Scenes(context.Context, fssrunner.ScenesQuery) (fssrunner.ScenesResult, error) {
	return fssrunner.ScenesResult{Total: 3}, nil
}
func (f *fakeRunner) Creators(context.Context, string) (fssrunner.CreatorsResult, error) {
	return fssrunner.CreatorsResult{Count: 2}, nil
}
func (f *fakeRunner) ConfigPath(context.Context) (fssrunner.ConfigPathResult, error) {
	return fssrunner.ConfigPathResult{Path: "/c"}, nil
}
func (f *fakeRunner) Doctor(context.Context) (fssrunner.DoctorResult, error) {
	return f.doctor, f.docErr
}
func (f *fakeRunner) Forget(ctx context.Context, o fssrunner.ForgetOptions) (fssrunner.ForgetResult, error) {
	f.fmu.Lock()
	f.forgets = append(f.forgets, o)
	f.fmu.Unlock()
	if f.forget == nil {
		return fssrunner.ForgetResult{Mode: "forget", Applied: o.Apply}, nil
	}
	return f.forget(ctx, o)
}
func (f *fakeRunner) Restore(_ context.Context, _, name string, apply bool) (fssrunner.ForgetResult, error) {
	f.fmu.Lock()
	f.restores = append(f.restores, name)
	f.fmu.Unlock()
	if f.restore == nil {
		return fssrunner.ForgetResult{Mode: "restore", Applied: apply, Restore: &fssrunner.RestoreInfo{}}, nil
	}
	return f.restore(name, apply)
}
func (f *fakeRunner) StartScrape(_ context.Context, o fssrunner.ScrapeOptions) (ScrapeRun, error) {
	f.started = append(f.started, o)
	return f.scrape()
}

type fakeRun struct {
	events chan fssrunner.Event
	done   chan struct{}
	res    fssrunner.ScrapeResult
	err    error
	stops  int
}

func newFakeRun() *fakeRun {
	return &fakeRun{events: make(chan fssrunner.Event, 8), done: make(chan struct{})}
}
func (r *fakeRun) Events() <-chan fssrunner.Event { return r.events }
func (r *fakeRun) Wait() (fssrunner.ScrapeResult, error) {
	<-r.done
	return r.res, r.err
}
func (r *fakeRun) Stop() { r.stops++ }

func good() fssrunner.Handshake {
	return fssrunner.Handshake{FormatVersion: 1, BuildInfo: fssrunner.BuildInfo{Version: "v1.37.0", OS: "linux", Arch: "amd64"}}
}

// harness builds a service whose locator and runner are fakes.
type harness struct {
	svc      *Service
	runner   *fakeRunner
	located  []string
	settings string
	events   []ScrapeEvent
	finished chan ScrapeFinished
	mu       sync.Mutex
}

func newHarness(t *testing.T, r *fakeRunner) *harness {
	t.Helper()
	h := &harness{runner: r, settings: filepath.Join(t.TempDir(), "fss-gui", "settings.json"), finished: make(chan ScrapeFinished, 4)}
	h.svc = New(Config{
		SettingsPath: h.settings,
		NewRunner:    func(string) Runner { return h.runner },
		Locate: func(explicit string) (string, string, error) {
			h.located = append(h.located, explicit)
			if explicit != "" {
				return explicit, SourceSetting, nil
			}
			return "/usr/bin/fss", SourcePath, nil
		},
		EmitEvent:    func(e ScrapeEvent) { h.mu.Lock(); h.events = append(h.events, e); h.mu.Unlock() },
		EmitFinished: func(f ScrapeFinished) { h.finished <- f },
		Logf:         func(string, ...any) {},
	})
	return h
}
