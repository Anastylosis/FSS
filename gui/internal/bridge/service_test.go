package bridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Anastylosis/FSS/gui/internal/fssrunner"
)

func TestStartupStates(t *testing.T) {
	notFound := &fssrunner.NotFoundError{Tried: []string{"/app/fss", "PATH"}}
	tests := []struct {
		name      string
		hs        fssrunner.Handshake
		hsErr     error
		locateErr error
		want      string
		supported bool
	}{
		{"ready", good(), nil, nil, StateReady, true},
		{"too new", fssrunner.Handshake{FormatVersion: 99}, nil, nil, StateTooNew, false},
		{"too old", fssrunner.Handshake{FormatVersion: 0}, nil, nil, StateTooOld, false},
		{"too old: flag unknown", fssrunner.Handshake{}, &fssrunner.CommandError{Code: fssrunner.CodeInvalidArgs, Message: "unknown flag: --offline"}, nil, StateTooOld, false},
		{"failed: process", fssrunner.Handshake{}, &fssrunner.ProcessError{ExitCode: 2, Stderr: "boom", Err: errors.New("decoding output")}, nil, StateFailed, false},
		{"failed: other command error", fssrunner.Handshake{}, &fssrunner.CommandError{Code: fssrunner.CodeConfig, Message: "bad config"}, nil, StateFailed, false},
		{"not found", fssrunner.Handshake{}, nil, notFound, StateNotFound, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, &fakeRunner{hs: tc.hs, hsErr: tc.hsErr})
			if tc.locateErr != nil {
				h.svc.locate = func(string) (string, string, error) { return "", "", tc.locateErr }
			}
			st := h.svc.Startup(context.Background())
			if st.State != tc.want {
				t.Fatalf("state = %s, want %s (error %v)", st.State, tc.want, st.Error)
			}
			if st.FormatSupported != tc.supported {
				t.Errorf("formatSupported = %v", st.FormatSupported)
			}
			if st.MinFormatVersion != MinFormatVersion || st.MaxFormatVersion != MaxFormatVersion {
				t.Errorf("range = %d..%d", st.MinFormatVersion, st.MaxFormatVersion)
			}
			if (tc.want == StateFailed || tc.want == StateNotFound) && st.Error == nil {
				t.Error("error missing")
			}
			if tc.want == StateReady {
				if !st.Found || st.FssPath != "/usr/bin/fss" || st.Source != SourcePath || st.Fss.Version != "v1.37.0" || st.Fss.OS != "linux" {
					t.Errorf("status = %+v", st)
				}
			}
		})
	}
}

func TestStartupTimeout(t *testing.T) {
	h := newHarness(t, &fakeRunner{hsWait: func(ctx context.Context) { <-ctx.Done() }})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	st := h.svc.Startup(ctx)
	if st.State != StateFailed || st.Error.Kind != KindTimeout {
		t.Fatalf("got %s %+v", st.State, st.Error)
	}
}

func TestSettingsRoundTrip(t *testing.T) {
	h := newHarness(t, &fakeRunner{hs: good()})
	if got := h.svc.GetSettings(); !got.CheckForUpdates || got.FssPath != "" {
		t.Fatalf("defaults = %+v", got)
	}
	st, err := h.svc.SetFssPath(context.Background(), "/opt/fss")
	if err != nil || st.State != StateReady || st.Source != SourceSetting {
		t.Fatalf("SetFssPath = %+v, %v", st, err)
	}
	if _, err := h.svc.SetCheckForUpdates(false); err != nil {
		t.Fatal(err)
	}
	again := New(Config{SettingsPath: h.settings, Logf: func(string, ...any) {}})
	if got := again.GetSettings(); got.FssPath != "/opt/fss" || got.CheckForUpdates || got.Version != 1 {
		t.Fatalf("reloaded = %+v", got)
	}
	var raw map[string]any
	b, _ := os.ReadFile(h.settings)
	if err := json.Unmarshal(b, &raw); err != nil || raw["fssPath"] != "/opt/fss" || raw["checkForUpdates"] != false {
		t.Fatalf("file = %s", b)
	}
	// Startup now uses the saved path.
	h.located = nil
	h.svc.Startup(context.Background())
	if len(h.located) != 1 || h.located[0] != "/opt/fss" {
		t.Errorf("located with %v", h.located)
	}
}

func TestSetFssPathFailureKeepsSavedPath(t *testing.T) {
	h := newHarness(t, &fakeRunner{hs: good()})
	if _, err := h.svc.SetFssPath(context.Background(), "/opt/fss"); err != nil {
		t.Fatal(err)
	}
	h.runner.hsErr = &fssrunner.ProcessError{Err: errors.New("not fss")}
	st, err := h.svc.SetFssPath(context.Background(), "/bin/ls")
	if err != nil || st.State != StateFailed {
		t.Fatalf("got %+v, %v", st, err)
	}
	if got := h.svc.GetSettings().FssPath; got != "/opt/fss" {
		t.Errorf("saved path = %q", got)
	}
	// A too-new fss still ran, so the choice is kept.
	h.runner.hsErr, h.runner.hs = nil, fssrunner.Handshake{FormatVersion: 99}
	if st, _ := h.svc.SetFssPath(context.Background(), "/opt/new"); st.State != StateTooNew {
		t.Fatal(st.State)
	}
	if got := h.svc.GetSettings().FssPath; got != "/opt/new" {
		t.Errorf("saved path = %q", got)
	}
	// Empty goes back to automatic lookup.
	h.runner.hs = good()
	if st, _ := h.svc.SetFssPath(context.Background(), ""); st.Source != SourcePath || h.svc.GetSettings().FssPath != "" {
		t.Errorf("clear: %+v", st)
	}
}

func TestSettingsAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "settings.json")
	s := settingsStore{path: p}
	for _, path := range []string{"/a", "/b"} {
		if err := s.save(Settings{FssPath: path, CheckForUpdates: true}); err != nil {
			t.Fatal(err)
		}
	}
	entries, _ := os.ReadDir(filepath.Dir(p))
	if len(entries) != 1 || entries[0].Name() != "settings.json" {
		t.Errorf("leftover files: %v", entries)
	}
	got, err := s.load()
	if err != nil || got.FssPath != "/b" {
		t.Errorf("load = %+v, %v", got, err)
	}
}

func TestSettingsCorruptFallsBackToDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(p, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := settingsStore{path: p}.load()
	if err == nil || !got.CheckForUpdates {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestMapError(t *testing.T) {
	tests := []struct {
		err        error
		kind, code string
	}{
		{&fssrunner.CommandError{Code: fssrunner.CodeUnsupportedURL, Message: "nope", Reason: "why", Stderr: "tail"}, KindCommand, fssrunner.CodeUnsupportedURL},
		{&fssrunner.ProcessError{ExitCode: 1, Stderr: "x", Err: errors.New("bad")}, KindProcess, ""},
		{&fssrunner.NotFoundError{Tried: []string{"PATH"}}, KindNotFound, "not_found"},
		{fssrunner.ErrBusy, KindBusy, "busy"},
		{context.DeadlineExceeded, KindTimeout, "timeout"},
		{context.Canceled, KindCanceled, "canceled"},
		{errors.New("other"), KindInternal, ""},
	}
	for _, tc := range tests {
		be := MapError(tc.err)
		if be.Kind != tc.kind || be.Code != tc.code || be.Message == "" {
			t.Errorf("%v -> %+v", tc.err, be)
		}
	}
	if MapError(nil) != nil {
		t.Error("nil must stay nil")
	}
	be := MapError(&fssrunner.CommandError{Message: "m", Reason: "r", Stderr: "s"})
	if be.Detail != "r\ns" {
		t.Errorf("detail = %q", be.Detail)
	}
	b, _ := json.Marshal(be)
	for _, k := range []string{`"kind"`, `"code"`, `"message"`, `"detail"`} {
		if !strings.Contains(string(b), k) {
			t.Errorf("json %s lacks %s", b, k)
		}
	}
}

func TestPassThroughErrorsAreBridgeErrors(t *testing.T) {
	h := newHarness(t, &fakeRunner{})
	h.svc.locate = func(string) (string, string, error) { return "", "", &fssrunner.NotFoundError{} }
	_, err := h.svc.Check(context.Background(), "u")
	var be *BridgeError
	if !errors.As(err, &be) || be.Kind != KindNotFound {
		t.Fatalf("err = %#v", err)
	}
}

func TestPassThroughs(t *testing.T) {
	h := newHarness(t, &fakeRunner{})
	ctx := context.Background()
	if c, err := h.svc.Check(ctx, "u"); err != nil || c.URL != "u" {
		t.Error(c, err)
	}
	if s, err := h.svc.ListStudios(ctx, fssrunner.StudiosQuery{}); err != nil || s.Count != 1 {
		t.Error(s, err)
	}
	if s, err := h.svc.Scenes(ctx, fssrunner.ScenesQuery{}); err != nil || s.Total != 3 {
		t.Error(s, err)
	}
	if c, err := h.svc.Creators(ctx); err != nil || c.Count != 2 {
		t.Error(c, err)
	}
	if c, err := h.svc.ConfigPath(ctx); err != nil || c.Path != "/c" {
		t.Error(c, err)
	}
	if v, err := h.svc.Version(ctx); err != nil || v.Version != "v9" {
		t.Error(v, err)
	}
}

func TestDoctorKeepsResultWhenChecksFail(t *testing.T) {
	res := fssrunner.DoctorResult{AllOK: false, Checks: []fssrunner.DoctorCheck{{Name: "x"}}}
	h := newHarness(t, &fakeRunner{doctor: res, docErr: &fssrunner.CommandError{Code: fssrunner.CodeError, Message: "checks failed"}})
	got, err := h.svc.Doctor(context.Background())
	if err != nil || len(got.Checks) != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	h.runner.doctor = fssrunner.DoctorResult{}
	if _, err := h.svc.Doctor(context.Background()); err == nil {
		t.Error("an empty result with an error must stay an error")
	}
}

// The library is only asked for when a database is configured and exists.
func TestLibraryReadsAreGated(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cfg     fssrunner.ConfigGetResult
		code    string
		listed  int
		wantErr bool
	}{
		{"no database configured", fssrunner.ConfigGetResult{Exists: true}, CodeNotSetUp, 0, true},
		{"configured, not created", fssrunner.ConfigGetResult{Exists: true, Database: "/d/fss.db"}, "", 0, false},
		{"configured and there", fssrunner.ConfigGetResult{Exists: true, Database: "/d/fss.db", DatabaseExists: true}, "", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg
			r := &fakeRunner{hs: good(), cfg: &cfg}
			h := newHarness(t, r)
			res, err := h.svc.ListStudios(context.Background(), fssrunner.StudiosQuery{Limit: 25})
			if be := MapError(err); (be != nil) != tc.wantErr || (be != nil && be.Code != tc.code) {
				t.Fatalf("err = %v", err)
			}
			if len(r.listed) != tc.listed {
				t.Fatalf("list-studios ran %d times", len(r.listed))
			}
			if !tc.wantErr && tc.listed == 0 && (res.Total == nil || *res.Total != 0 || res.Studios == nil) {
				t.Fatalf("empty page = %+v", res)
			}
		})
	}
	r := &fakeRunner{hs: good(), cfgErr: &fssrunner.CommandError{Code: fssrunner.CodeConfig, Message: "parsing config"}}
	h := newHarness(t, r)
	if _, err := h.svc.ListStudios(context.Background(), fssrunner.StudiosQuery{}); MapError(err).Code != fssrunner.CodeConfig || len(r.listed) != 0 {
		t.Fatalf("unreadable config: %v", err)
	}
}

func TestStartupNeedsConfigCommands(t *testing.T) {
	h := newHarness(t, &fakeRunner{hs: good(), oldFss: true})
	st := h.svc.Startup(context.Background())
	if st.State != StateTooOld || !st.NeedsNewerFss || st.Fss == nil {
		t.Fatalf("%+v", st)
	}
}

func TestStartupFssVersionMinimum(t *testing.T) {
	for _, tc := range []struct {
		version string
		want    string
	}{
		{"v1.36.0", StateTooOld},
		{"1.36.9", StateTooOld},
		{"v1.37.0", StateReady},
		{"v1.38.2", StateReady},
		{"v2.0.0", StateReady},
		{"dev", StateReady},
		{"", StateReady},
	} {
		hs := good()
		hs.Version = tc.version
		st := newHarness(t, &fakeRunner{hs: hs}).svc.Startup(context.Background())
		if st.State != tc.want || st.NeedsNewerFss != (tc.want == StateTooOld) || st.MinFssVersion != "1.37.0" {
			t.Errorf("%q: state %s, needsNewer %v, min %q", tc.version, st.State, st.NeedsNewerFss, st.MinFssVersion)
		}
	}
	hs := good()
	hs.Version = "dev"
	if st := newHarness(t, &fakeRunner{hs: hs, oldFss: true}).svc.Startup(context.Background()); st.State != StateTooOld {
		t.Errorf("dev build without the commands: state %s", st.State)
	}
}
